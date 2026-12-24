package main

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opssecurity.go: the Security tab. Certificates with the days they had left at the capture, who signed
// them and what renews them; Secrets by name, with everything that uses each and whether it is there.
// What the operator may do is in opsrbac.go.
//
// The archive has a certificate as openssl's text, in <ns>/<secret name>, and never a Secret's values.

type opsSecurityView struct {
	Certs       []opsCertRow    `json:"certs"`
	Secrets     []opsSecretRow  `json:"secrets"`
	CertManager opsCertManager  `json:"certManager"`
	RBAC        []opsRBACView   `json:"rbac"`
	Denied      []opsRBACDenied `json:"denied"` // refusals the logs hold, of accounts that are no operator's
	Notes       []string        `json:"notes"`
}

// opsCertManager says whether something in this cluster renews certificates.
type opsCertManager struct {
	State string    `json:"state"` // installed | absent | unknown
	Text  string    `json:"text"`
	Cites []opsCite `json:"cites"`
}

type opsCertRow struct {
	Secret   string   `json:"secret"`
	NS       string   `json:"ns"`
	Entry    string   `json:"entry"`
	Subject  string   `json:"subject,omitempty"`
	Issuer   string   `json:"issuer,omitempty"`
	NotAfter int64    `json:"notAfter,omitempty"`
	Days     int      `json:"days"` // left at the capture; negative: expired
	Tone     string   `json:"tone"`
	Renewal  string   `json:"renewal,omitempty"` // what renews it, or that nothing does
	Cluster  string   `json:"cluster,omitempty"`
	Cite     *opsCite `json:"cite,omitempty"`

	NotBefore int64    `json:"notBefore,omitempty"`
	Left      string   `json:"left"` // "12 days left", "expired 3 days ago", "no real end date"
	CA        bool     `json:"ca,omitempty"`
	Chain     opsChain `json:"chain"`
	Names     []string `json:"names"`     // the names it covers
	Uncovered []string `json:"uncovered"` // Services of the cluster it does not
	NamesNote string   `json:"namesNote,omitempty"`
	Renew     string   `json:"renew"`             // set | none | unneeded | with (the one beside it) | unknown
	RenewAt   int64    `json:"renewAt,omitempty"` // when it is to be renewed
	RenewHow  string   `json:"renewHow,omitempty"`
	RenewCite *opsCite `json:"renewCite,omitempty"`
	Maker     string   `json:"maker,omitempty"`  // operator | cert-manager | somebody
	System    bool     `json:"system,omitempty"` // the Kubernetes cluster's own, no database's
}

// opsChain is who signed a certificate, as far as the capture shows.
type opsChain struct {
	State string    `json:"state"` // root | self | matches | names | mismatch | absent
	Text  string    `json:"text"`
	Tone  string    `json:"tone"`
	Trust string    `json:"trust"`
	By    string    `json:"by,omitempty"` // "<secret>, ca.crt"
	Cites []opsCite `json:"cites"`
}

type opsSecretRow struct {
	NS      string    `json:"ns"`
	Name    string    `json:"name"`
	State   string    `json:"state"` // present | absent | unknown (the capture does not list Secrets)
	UsedBy  []opsRef  `json:"usedBy"`
	Why     string    `json:"why,omitempty"`
	Cluster string    `json:"cluster,omitempty"`
	Cites   []opsCite `json:"cites,omitempty"`

	Tone     string         `json:"tone"`
	Kind     string         `json:"kind"`     // what it is for, in a word or two
	Optional bool           `json:"optional"` // everything that names it can do without it
	Uses     []opsSecretUse `json:"uses"`
	NoKeys   []string       `json:"noKeys"` // keys that are asked for and are not in it
	At       int64          `json:"at,omitempty"`
}

// opsSecretUse is one way something uses a Secret.
type opsSecretUse struct {
	Obj      opsRef `json:"obj"`
	How      string `json:"how"`            // "mounted as volume ssl", "variable MYSQL_PASSWORD"
	Path     string `json:"path,omitempty"` // where the object says so
	Key      string `json:"key,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/security", Group: gOpSum, Handler: m((*App).handleOpsSecurity),
			Summary: "Certificates with their chain and what renews them, Secrets by name with their users, and what the operator may do: ?src=, ?cluster=."})
}

func (a *App) handleOpsSecurity(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, c.Security().pick(c.opsPick(r)))
}

func (v *opsSecurityView) pick(id string) *opsSecurityView {
	out := *v
	out.Certs = opsPicked(v.Certs, id, func(r opsCertRow) string { return r.Cluster })
	out.Secrets = opsPicked(v.Secrets, id, func(r opsSecretRow) string { return r.Cluster })
	return &out
}

func opsSecurityOf(c *opsCase) *opsSecurityView {
	v := &opsSecurityView{CertManager: opsCertManagerOf(c)}
	certs := opsCertsOf(c)
	v.Certs = opsSome(opsCertRows(c, certs, v.CertManager))
	v.Secrets = opsSome(opsSecretRows(c, certs))
	v.RBAC, v.Denied = opsRBACOf(c)
	v.Notes = []string{"Names only. No value of a Secret is in a capture, and none is shown."}
	if len(v.Certs) == 0 {
		v.Notes = append(v.Notes, "No certificate is in this capture.")
	}
	return v
}

// ---------------------------------------------------------------- certificates, read

// opsCert is one certificate as openssl wrote it.
type opsCert struct {
	ns, secret, entry   string
	file                string
	line                int // of "Certificate:"
	subject, issuer     string
	subjectAt, issuerAt int
	from, to            time.Time
	toAt                int
	ca                  bool
	ski, aki            string
	skiAt, akiAt        int
	names               []string
	namesAt             int
}

func (x *opsCert) where() string { return x.secret + ", " + orDefault(x.entry, "its certificate") }

// selfSigned: its own key signed it. Two certificates can carry one name, so the key's id decides
// where it is written.
func (x *opsCert) selfSigned() bool {
	return x.subject != "" && x.subject == x.issuer && (x.aki == "" || x.ski == "" || x.aki == x.ski)
}

var (
	opsCertEntry  = regexp.MustCompile(`^(?:--- Decoded )?([a-zA-Z0-9._-]+\.(?:crt|pem|cert|cer|ca-roots|crt-combined)|[a-zA-Z0-9._-]+)(?: ---)?$`)
	opsCertHexID  = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}:){7,}[0-9A-Fa-f]{2}`)
	opsCertDNSish = regexp.MustCompile(`(?:DNS|IP Address|URI):([^,\s]+)`)
)

const opsCertTime = "Jan _2 15:04:05 2006 MST"

func opsCertsOf(c *opsCase) []*opsCert {
	return opsMemo(c, "certs", func() []*opsCert { return opsCertsIn(c) })
}

// opsCertsIn reads every certificate of the capture, a file at a time, with its lines.
func opsCertsIn(c *opsCase) (out []*opsCert) {
	files := make([]string, 0, 8)
	for name, data := range c.Files {
		p := strings.Split(name, "/")
		if len(p) == 2 && !strings.Contains(p[1], ".yaml") && !strings.Contains(p[1], ".json") && p[1] != "errors.txt" &&
			strings.Contains(string(data), "Certificate:") {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	for _, name := range files {
		ns, secret, _ := strings.Cut(name, "/")
		out = append(out, opsParseCerts(ns, secret, name, string(c.Files[name]))...)
	}
	return out
}

func opsParseCerts(ns, secret, file, text string) (out []*opsCert) {
	entry, next := "", ""
	var x *opsCert
	for i, raw := range strings.Split(text, "\n") {
		l, n := strings.TrimRight(raw, "\r "), i+1
		t := strings.TrimSpace(l)
		if t == "Certificate:" {
			x = &opsCert{ns: ns, secret: secret, entry: entry, file: file, line: n}
			out, next = append(out, x), ""
			continue
		}
		if l == t && t != "" {
			if m := opsCertEntry.FindStringSubmatch(t); m != nil {
				entry, x = m[1], nil
				continue
			}
		}
		if x == nil {
			continue
		}
		if next != "" && t != "" {
			switch next {
			case "ski":
				x.ski, x.skiAt = strings.ToUpper(opsCertHexID.FindString(t)), n
			case "aki":
				x.aki, x.akiAt = strings.ToUpper(opsCertHexID.FindString(t)), n
			case "names":
				for _, m := range opsCertDNSish.FindAllStringSubmatch(t, -1) {
					x.names = append(x.names, m[1])
				}
				x.namesAt = n
			}
			next = ""
			continue
		}
		key, val, _ := strings.Cut(t, ":")
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "Subject":
			x.subject, x.subjectAt = val, n
		case "Issuer":
			x.issuer, x.issuerAt = val, n
		case "Not Before":
			x.from, _ = time.Parse(opsCertTime, val)
		case "Not After":
			x.to, _ = time.Parse(opsCertTime, val)
			x.toAt = n
		case "X509v3 Subject Key Identifier":
			next = "ski"
		case "X509v3 Authority Key Identifier":
			next = "aki"
		case "X509v3 Subject Alternative Name":
			next = "names"
		case "CA":
			x.ca = strings.HasPrefix(val, "TRUE")
		}
	}
	return slices.DeleteFunc(out, func(x *opsCert) bool { return x.to.IsZero() })
}

// opsDays is whole days between two times, rounded down: 0 on the last day, negative once it is over.
// By seconds, since a certificate that ends in the year 9999 is more than a Duration holds.
func opsDays(from, to time.Time) int {
	s := to.Unix() - from.Unix()
	if s < 0 {
		return int((s - 86399) / 86400)
	}
	return int(s / 86400)
}

const opsCertForever = 36500 // days from which an end date is none

func opsLeftText(days int) string {
	switch {
	case days >= opsCertForever:
		return "no real end date"
	case days < -1: // rounded down: -2 is more than one whole day
		return "expired " + whyCount(-days-1, "day", "days") + " before the capture"
	case days < 0:
		return "expired within a day before the capture"
	case days == 0:
		return "expires within a day"
	case days == 1:
		return "1 day left"
	}
	return fmt.Sprintf("%d days left", days)
}

// ---------------------------------------------------------------- the chain

// opsChainOf finds what signed a certificate. The text has no signature that could be checked here, so
// a match is by the key's id, which both write, and by the names alone where they do not.
func opsChainOf(c *opsCase, x *opsCert, all []*opsCert) opsChain {
	cite := func(y *opsCert, line int, mark, claim string) opsCite { return c.CiteLine(y.file, line, mark, claim) }
	if x.selfSigned() {
		ch := opsChain{State: "root", Tone: "good", Trust: opsRecorded, Text: "A root: it signed itself, as a certificate authority does."}
		if !x.ca {
			ch.State, ch.Tone = "self", "warn"
			ch.Text = "It signed itself and is no authority, so a client accepts it only if it is given this very certificate."
		}
		ch.Cites = []opsCite{cite(x, x.issuerAt, x.issuer, "Its issuer is itself")}
		return ch
	}
	var named, own []*opsCert // authorities with the issuer's name; the authorities of its own Secret
	for _, y := range all {
		if y == x || !y.ca || y.ns != x.ns {
			continue
		}
		if y.secret == x.secret {
			own = append(own, y)
		}
		if y.subject == x.issuer {
			named = append(named, y)
		}
	}
	sort.SliceStable(named, func(i, j int) bool { return named[i].secret == x.secret && named[j].secret != x.secret })
	issuer := cite(x, x.issuerAt, x.issuer, "It names its issuer")
	for _, y := range named {
		if x.aki == "" || y.ski == "" || x.aki != y.ski {
			continue
		}
		ch := opsChain{State: "matches", Tone: "good", Trust: opsRecorded, By: y.where(), Text: "Signed by the authority in " + y.where() + ": the ids of the key are the same.",
			Cites: []opsCite{cite(x, x.akiAt, x.aki, "The id of the key that signed it"), cite(y, y.skiAt, y.ski, "The id of the authority's key")}}
		if len(own) > 0 && y.secret != x.secret {
			ch.State, ch.Tone, ch.Trust = "mismatch", "bad", opsRecorded
			ch.Text = "The authority beside it, " + own[0].where() + ", did not sign it. " + y.where() + " did. Whoever trusts the one beside it refuses this certificate."
			ch.Cites = append(ch.Cites, cite(own[0], own[0].skiAt, own[0].ski, "The id of the key beside it"))
		}
		return ch
	}
	for _, y := range own {
		switch {
		case y.subject != x.issuer:
			return opsChain{State: "mismatch", Tone: "bad", Trust: opsRecorded, By: y.where(),
				Text:  "The authority beside it is " + orDefault(y.subject, "without a name") + ", and its issuer is " + orDefault(x.issuer, "not named") + ". Whoever trusts the one beside it refuses this certificate.",
				Cites: []opsCite{issuer, cite(y, y.subjectAt, y.subject, "The authority beside it")}}
		case x.aki != "" && y.ski != "":
			return opsChain{State: "mismatch", Tone: "bad", Trust: opsRecorded, By: y.where(),
				Text:  "The authority beside it has the right name and another key. Whoever trusts it refuses this certificate.",
				Cites: []opsCite{cite(x, x.akiAt, x.aki, "The id of the key that signed it"), cite(y, y.skiAt, y.ski, "The id of the key beside it")}}
		case !x.from.IsZero() && y.from.Sub(x.from) > time.Hour:
			return opsChain{State: "names", Tone: "warn", Trust: opsInferred, By: y.where(),
				Text:  "The authority beside it has the right name, and was made after this certificate. An earlier one of the same name may have signed it.",
				Cites: []opsCite{issuer, cite(y, y.subjectAt, y.subject, "The authority beside it")}}
		}
	}
	if len(named) > 0 {
		y := named[0]
		return opsChain{State: "names", Tone: "good", Trust: opsInferred, By: y.where(),
			Text:  "The authority in " + y.where() + " has the name of its issuer. The certificate does not write the id of the key that signed it, so the name is all there is to go by.",
			Cites: []opsCite{issuer, cite(y, y.subjectAt, y.subject, "The authority's name")}}
	}
	return opsChain{State: "absent", Tone: "none", Trust: opsMissing, Text: "Its issuer, " + orDefault(x.issuer, "without a name") + ", is not in the capture.", Cites: []opsCite{issuer}}
}

// ---------------------------------------------------------------- the names it covers

// opsCovers says whether a certificate's names cover a host. A * stands for one label.
func opsCovers(names []string, host string) bool {
	for _, n := range names {
		if strings.EqualFold(n, host) {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if _, tail, ok := strings.Cut(host, "."); ok && strings.EqualFold(tail, rest) {
				return true
			}
		}
	}
	return false
}

// opsServerCert says whether a Secret holds the certificate that clients of a cluster are shown, and by
// which Services they come.
func opsServerCert(c *opsCase, cr *opsObj, x *opsCert) (hosts []string, is bool) {
	if cr == nil || x.ca {
		return nil, false
	}
	n := cr.Metadata.Name
	on := func(p string) bool { return cr.Str(p) == "true" }
	switch opsEngines[strings.ToLower(cr.Kind)] {
	case "pxc":
		if x.secret != firstNonEmpty(cr.Str("spec.pxc.sslSecretName"), cr.Str("spec.sslSecretName"), n+"-ssl") {
			return nil, false
		}
		hosts = []string{n + "-pxc"}
		if on("spec.haproxy.enabled") {
			hosts = append(hosts, n+"-haproxy")
		}
		if on("spec.proxysql.enabled") {
			hosts = append(hosts, n+"-proxysql")
		}
	case "ps":
		if x.secret != orDefault(cr.Str("spec.sslSecretName"), n+"-ssl") {
			return nil, false
		}
		hosts = []string{n + "-mysql-primary"}
		if on("spec.proxy.haproxy.enabled") {
			hosts = append(hosts, n+"-haproxy")
		}
		if on("spec.proxy.router.enabled") {
			hosts = append(hosts, n+"-router")
		}
	case "psmdb":
		if x.secret != orDefault(cr.Str("spec.secrets.ssl"), n+"-ssl") {
			return nil, false
		}
		for _, rs := range opsList(cr.Get("spec.replsets")) {
			hosts = append(hosts, n+"-"+orDefault(opsText1(rs["name"]), "rs0"))
		}
		if on("spec.sharding.enabled") {
			hosts = append(hosts, n+"-mongos")
		}
	case "pg", "pgo":
		if x.secret != n+"-cluster-cert" {
			return nil, false
		}
		hosts = []string{n + "-primary", n + "-replicas"}
	case "cnpg":
		if x.secret != orDefault(cr.Str("spec.certificates.serverTLSSecret"), n+"-server") {
			return nil, false
		}
		hosts = []string{n + "-rw", n + "-ro", n + "-r"}
	default:
		return nil, false
	}
	// Where the capture lists Services, only one that is there can be connected to.
	if svcs := opsServicesIn(c, cr.Metadata.Namespace); len(svcs) > 0 {
		hosts = slices.DeleteFunc(hosts, func(h string) bool { return !svcs[h] })
	}
	return hosts, true
}

func opsServicesIn(c *opsCase, ns string) map[string]bool {
	out := map[string]bool{}
	for _, o := range c.Kind("Service") {
		if o.Metadata.Namespace == ns {
			out[o.Metadata.Name] = true
		}
	}
	return out
}

// ---------------------------------------------------------------- what renews it

func opsCertManagerOf(c *opsCase) opsCertManager {
	for _, o := range c.Objs {
		if k8sGroupOf(o.k3dRawItem) == "cert-manager.io" {
			return opsCertManager{State: "installed", Text: "cert-manager is in this cluster, and renews the certificates that have a Certificate object.",
				Cites: []opsCite{c.Cite(o, "kind", o.Kind+" "+o.Metadata.Name+" is one of its objects")}}
		}
	}
	for _, o := range c.Kind("Deployment") {
		for _, ct := range opsList(o.Get("spec.template.spec.containers")) {
			if strings.Contains(opsText1(ct["image"]), "cert-manager-controller") {
				return opsCertManager{State: "installed", Text: "cert-manager runs in this cluster.",
					Cites: []opsCite{c.Cite(o, "spec.template.spec.containers[name="+opsText1(ct["name"])+"].image", "cert-manager's controller")}}
			}
		}
	}
	crds := c.Kind("CustomResourceDefinition")
	for _, o := range crds {
		if o.Metadata.Name == "certificates.cert-manager.io" {
			return opsCertManager{State: "installed", Text: "cert-manager's object kinds are installed. No Certificate object is in the capture, and no pod of its controller.",
				Cites: []opsCite{c.Cite(o, "metadata.name", "Its Certificate kind is installed")}}
		}
	}
	if len(crds) > 0 {
		return opsCertManager{State: "absent", Text: "cert-manager is not installed: its object kinds are not among the cluster's.",
			Cites: []opsCite{{Claim: fmt.Sprintf("%d kinds are listed, and none is cert-manager's", len(crds)), File: crds[0].File}}}
	}
	for _, o := range c.Kind("Deployment") {
		if o.Metadata.Namespace == "kube-system" { // the collector read the whole cluster
			return opsCertManager{State: "absent", Text: "cert-manager does not run: the capture covers every namespace, and none has its controller.", Cites: []opsCite{}}
		}
	}
	return opsCertManager{State: "unknown", Text: "Whether cert-manager is installed is not in the capture.", Cites: []opsCite{}}
}

// opsRenewal is what will replace a certificate before it ends.
type opsRenewal struct {
	state, text, how, maker string
	at                      int64
	cite                    *opsCite
	tone                    string // "" leaves the tone to the days left
}

// opsRenewalOf: a cert-manager Certificate says it itself. Otherwise what each operator does with the
// certificates it makes, read from the operators' own source at the releases named in `how`.
func opsRenewalOf(c *opsCase, x *opsCert, cr *opsObj, cm opsCertManager) opsRenewal {
	for _, o := range c.Kind("Certificate") {
		if k8sGroupOf(o.k3dRawItem) != "cert-manager.io" || o.Metadata.Namespace != x.ns || o.Str("spec.secretName") != x.secret {
			continue
		}
		return opsCertObject(c, o, x)
	}
	if x.entry != "" && x.ca && !x.selfSignedAlone(c) { // a copy of the authority beside a certificate goes with it
		return opsRenewal{state: "with", text: "It is replaced together with the certificate beside it.", maker: ""}
	}
	eng, user := "", ""
	if cr != nil {
		eng = opsEngines[strings.ToLower(cr.Kind)]
		for _, p := range []string{"spec.customTLSSecret.name", "spec.customRootCATLSSecret.name", "spec.customReplicationTLSSecret.name", "spec.proxy.pgBouncer.customTLSSecret.name",
			"spec.certificates.serverCASecret", "spec.certificates.serverTLSSecret", "spec.certificates.clientCASecret", "spec.certificates.replicationTLSSecret",
			"spec.secrets.customTLSSecret.name"} {
			if cr.Str(p) == x.secret {
				user = p
			}
		}
		if p := cr.Str("spec.tls.certManagementPolicy"); p == "userProvidedOnly" {
			user = "spec.tls.certManagementPolicy"
		}
	}
	if user != "" {
		ct := c.Cite(cr, user, "The custom resource says that the certificate is given to it")
		return opsRenewal{state: "none", maker: "somebody", cite: &ct, text: "It was given to the operator, which does not renew it. Whoever made it has to."}
	}
	org := opsDN(x.subject, "O")
	issuerCN := opsDN(x.issuer, "CN")
	byOperator := opsDN(x.issuer, "O") == "Root CA" && issuerCN == ""
	switch {
	case byOperator && org == "PXC":
		return opsRenewal{state: "none", maker: "operator", how: "operator 1.20.0's source",
			text: "The operator made it and does not renew it: it makes these certificates only when their Secret is not there."}
	case byOperator && (org == "PSMDB" || org == "PS" || org == "Root CA"):
		if opsDays(c.At, x.to) >= opsCertForever {
			return opsRenewal{state: "unneeded", maker: "operator", text: "The operator made it without a real end date, so it need not be renewed."}
		}
		return opsRenewal{state: "none", maker: "operator", text: "The operator made it, and makes a new one only when the names in it change."}
	case (eng == "pg" || eng == "pgo") && issuerCN == "postgres-operator-ca":
		if x.selfSigned() {
			return opsRenewal{state: "set", maker: "operator", how: "operator 3.1.1's source", text: "The operator makes a new authority when this one has expired."}
		}
		at := x.to.Add(-x.to.Sub(x.from) / 3)
		return opsRenewal{state: "set", maker: "operator", at: at.UnixMilli(), how: "operator 3.1.1's source", text: "The operator renews it by itself when a third of its life is left."}
	case eng == "cnpg" && (x.secret == cr.Metadata.Name+"-ca" || x.secret == cr.Metadata.Name+"-server" || x.secret == cr.Metadata.Name+"-replication"):
		return opsRenewal{state: "set", maker: "operator", at: x.to.AddDate(0, 0, -7).UnixMilli(), how: "CloudNativePG's documentation; the week is a setting of the operator",
			text: "The operator renews it by itself a week before it ends."}
	}
	if (eng == "pxc" || eng == "ps" || eng == "psmdb" || eng == "pg") && strings.HasSuffix(issuerCN, "-ca") && issuerCN == cr.Metadata.Name+"-ca" {
		r := opsRenewal{state: "unknown", maker: "cert-manager", text: "cert-manager made it, by the name of its authority. Its Certificate object is not in the capture, so whether it is still renewed is not known."}
		if cm.State == "absent" {
			r.state, r.text = "none", "cert-manager made it, by the name of its authority, and is no longer in this cluster. Nothing renews it."
		} else if len(c.Kind("Certificate", "Issuer")) > 0 || len(c.Kind("CustomResourceDefinition")) > 0 {
			r.state, r.text = "none", "cert-manager made it, by the name of its authority, and no Certificate object is left for it. Nothing renews it."
		}
		return r
	}
	return opsRenewal{state: "unknown", maker: "somebody", text: "Neither the operator nor cert-manager made it, as far as the capture shows. Whoever did has to renew it."}
}

// selfSignedAlone: an authority that is the main thing in its Secret, not a copy beside a certificate.
func (x *opsCert) selfSignedAlone(c *opsCase) bool {
	for _, y := range opsCertsOf(c) {
		if y.ns == x.ns && y.secret == x.secret && !y.ca {
			return false
		}
	}
	return true
}

// opsDN is one part of a name as openssl writes it: "O = Root CA, CN = x".
func opsDN(dn, key string) string {
	for _, p := range strings.Split(dn, ",") {
		if k, v, ok := strings.Cut(p, "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func opsCertObject(c *opsCase, o *opsObj, x *opsCert) opsRenewal {
	name := o.Metadata.Name
	r := opsRenewal{state: "set", maker: "cert-manager", at: opsMS(o.Str("status.renewalTime"))}
	r.text = "cert-manager renews it, by Certificate " + name + "."
	ct := c.Cite(o, "spec.secretName", "Certificate "+name+" writes this Secret")
	r.cite = &ct
	if o.Str("status.conditions[type=Ready].status") == "False" {
		ct := c.Cite(o, "status.conditions[type=Ready].message", "Certificate "+name+" is not ready")
		r.cite, r.tone = &ct, "bad"
		r.text = "Certificate " + name + " is not ready, so cert-manager is not renewing it" + whyColon(k8sMaskText(whyCut(o.Str("status.conditions[type=Ready].message"), 200))) + "."
	}
	kind, issuer := orDefault(o.Str("spec.issuerRef.kind"), "Issuer"), o.Str("spec.issuerRef.name")
	if group := o.Str("spec.issuerRef.group"); issuer == "" || group != "" && group != "cert-manager.io" {
		return r
	}
	ns := x.ns
	if kind == "ClusterIssuer" {
		ns = ""
	}
	is := c.Obj(kind, ns, issuer)
	switch {
	case is == nil && len(c.Kind(kind)) > 0:
		ct := c.Cite(o, "spec.issuerRef.name", "It is to be signed by "+kind+" "+issuer)
		r.state, r.tone, r.cite = "none", "warn", &ct
		r.text = kind + " " + issuer + ", which should sign it, is not in the cluster. Certificate " + name + " cannot be renewed."
	case is == nil:
		r.text += " " + kind + " " + issuer + ", which signs it, is not in the capture."
	case is.Str("status.conditions[type=Ready].status") == "False":
		ct := c.Cite(is, "status.conditions[type=Ready].message", kind+" "+issuer+" is not ready")
		r.state, r.tone, r.cite = "none", "warn", &ct
		r.text = kind + " " + issuer + ", which signs it, is not ready" + whyColon(k8sMaskText(whyCut(is.Str("status.conditions[type=Ready].message"), 200))) + ". It cannot be renewed."
	}
	return r
}

// opsCertTone: how pressing the days left are, given what renews it.
func opsCertTone(days int, r opsRenewal, at time.Time) string {
	switch {
	case days < 0:
		return "bad"
	case days >= opsCertForever:
		return "good"
	case r.tone != "":
		return r.tone
	case r.state == "set":
		if days <= 7 || r.at > 0 && at.UnixMilli()-r.at > 48*3600*1000 { // it should have been renewed by now
			return "warn"
		}
		return "good"
	case days <= 30:
		return "warn"
	}
	return "good"
}

func opsCertRows(c *opsCase, certs []*opsCert, cm opsCertManager) (out []opsCertRow) {
	for _, x := range certs {
		ref := &opsRef{Kind: "Secret", NS: x.ns, Name: x.secret}
		id := opsClusterNamed(c, ref)
		var cr *opsObj
		if cl := c.Cluster(id); cl != nil {
			cr = opsEngineCR(c, c.ByRef(cl.Obj))
		}
		system := k8sSystemNS(x.ns) || isSystemNamespace(x.ns)
		days := opsDays(c.At, x.to)
		left := opsLeftText(days)
		rn := opsRenewalOf(c, x, cr, cm)
		if system && rn.maker == "somebody" {
			rn.text = "It belongs to the Kubernetes cluster itself, not to a database. Whether something renews it is not in the capture."
		}
		cite := c.CiteLine(x.file, x.toAt, strings.TrimSpace(strings.TrimPrefix(opsLineOf(c, x.file, x.toAt), "Not After :")), "It ends then: "+left)
		cite.Obj, cite.At = ref, x.to.UnixMilli()
		r := opsCertRow{Secret: x.secret, NS: x.ns, Entry: x.entry, Subject: x.subject, Issuer: x.issuer, NotAfter: x.to.UnixMilli(), NotBefore: x.from.UnixMilli(),
			Days: days, Left: left, Tone: opsCertTone(days, rn, c.At), Renewal: rn.text, Renew: rn.state, RenewAt: rn.at, RenewHow: rn.how, RenewCite: rn.cite, Maker: rn.maker,
			Cluster: id, Cite: &cite, CA: x.ca, System: system, Chain: opsChainOf(c, x, certs), Names: opsSome(x.names), Uncovered: []string{}}
		if rn.state == "set" && rn.at > 0 && r.Tone == "warn" && days >= 0 {
			r.Renewal += " It should have been renewed by now."
		}
		if !x.from.IsZero() && x.from.After(c.At.Add(5*time.Minute)) {
			r.Tone, r.Left = "bad", "not valid yet at the capture"
		}
		if hosts, is := opsServerCert(c, cr, x); is {
			for _, h := range hosts {
				if !opsCovers(x.names, h) && !opsCovers(x.names, h+"."+x.ns) {
					r.Uncovered = append(r.Uncovered, h)
				}
			}
			if len(r.Uncovered) > 0 {
				r.NamesNote = "It does not cover " + joinAnd(r.Uncovered) + ". A client that connects there and checks the server's name is refused; one that checks only the authority is not."
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.System != b.System {
			return !a.System
		}
		if a.Days != b.Days {
			return a.Days < b.Days
		}
		if a.NS+"/"+a.Secret != b.NS+"/"+b.Secret {
			return a.NS+"/"+a.Secret < b.NS+"/"+b.Secret
		}
		return !a.CA && b.CA
	})
	return out
}

func opsLineOf(c *opsCase, file string, n int) string {
	if l := c.Lines(file); n > 0 && n <= len(l) {
		return strings.TrimSpace(l[n-1])
	}
	return ""
}

// opsEngineCR is the resource of the operator that runs the database: for OpenEverest the one below its
// own.
func opsEngineCR(c *opsCase, cr *opsObj) *opsObj {
	if cr != nil && strings.EqualFold(cr.Kind, "DatabaseCluster") {
		for _, o := range c.To(cr, edgeOwns) {
			if k8sIsDatabaseKind(o.Kind) {
				return o
			}
		}
	}
	return cr
}

// opsClusterNamed is the cluster of a thing the capture has no object for: the one whose name it begins
// with, or the namespace's only one.
func opsClusterNamed(c *opsCase, r *opsRef) string {
	best, id := -1, ""
	for _, cl := range c.Clusters() {
		if cl.NS != r.NS || cl.Obj == nil {
			continue
		}
		n := cl.Obj.Name
		if (r.Name == n || strings.HasPrefix(r.Name, n+"-") || strings.HasPrefix(r.Name, "internal-"+n)) && len(n) > best {
			best, id = len(n), cl.ID
		}
	}
	if id != "" {
		return id
	}
	return c.ClusterOf(r)
}

// ---------------------------------------------------------------- Secrets by name

// opsSecretBook gathers every use of a Secret.
type opsSecretBook struct {
	c    *opsCase
	rows map[string]*opsSecretRow
	seen map[string]bool
}

var opsObjName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

func (b *opsSecretBook) use(o *opsObj, name string, u opsSecretUse) {
	// A name that no object can have is no name: it is not repeated here, since it could be a value.
	if o == nil || !opsObjName.MatchString(name) || k8sSystemNS(o.Metadata.Namespace) || isSystemNamespace(o.Metadata.Namespace) {
		return
	}
	key := o.Metadata.Namespace + "/" + name
	r := b.rows[key]
	if r == nil {
		r = &opsSecretRow{NS: o.Metadata.Namespace, Name: name, UsedBy: []opsRef{}, Uses: []opsSecretUse{}, NoKeys: []string{}}
		b.rows[key] = r
	}
	u.Obj = *o.Ref()
	id := key + "|" + o.Kind + "/" + o.Metadata.Name + "|" + u.How + "|" + u.Key
	if b.seen[id] {
		return
	}
	b.seen[id] = true
	r.Uses = append(r.Uses, u)
	if !slices.ContainsFunc(r.UsedBy, func(x opsRef) bool { return x.Kind == o.Kind && x.Name == o.Metadata.Name }) {
		r.UsedBy = append(r.UsedBy, *o.Ref())
	}
}

// podSpec notes what a pod's spec, or a template's at `at`, asks of Secrets.
func (b *opsSecretBook) podSpec(o *opsObj, at string) {
	list := func(p string) []map[string]any { return opsList(o.Get(at + "." + p)) }
	yes := func(m map[string]any) bool { return opsText1(m["optional"]) == "true" }
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	for _, v := range list("volumes") {
		name := opsText1(v["name"])
		p := at + ".volumes[name=" + name + "]"
		if s := obj(v["secret"]); s != nil {
			b.use(o, opsText1(s["secretName"]), opsSecretUse{How: "mounted as volume " + name, Path: p + ".secret.secretName", Optional: yes(s)})
			for _, it := range opsList(s["items"]) {
				b.use(o, opsText1(s["secretName"]), opsSecretUse{How: "key " + opsText1(it["key"]) + " of volume " + name, Key: opsText1(it["key"]), Path: p + ".secret.secretName", Optional: yes(s)})
			}
		}
		for i, src := range opsList(obj(v["projected"])["sources"]) {
			s := obj(src["secret"])
			if s == nil {
				continue
			}
			sp := fmt.Sprintf("%s.projected.sources[%d].secret.name", p, i)
			b.use(o, opsText1(s["name"]), opsSecretUse{How: "mounted in volume " + name, Path: sp, Optional: yes(s)})
			for _, it := range opsList(s["items"]) {
				b.use(o, opsText1(s["name"]), opsSecretUse{How: "key " + opsText1(it["key"]) + " of volume " + name, Key: opsText1(it["key"]), Path: sp, Optional: yes(s)})
			}
		}
		for _, k := range []string{"csi", "flexVolume", "rbd", "cephfs", "iscsi", "azureFile"} {
			m := obj(v[k])
			for _, f := range []string{"nodePublishSecretRef", "secretRef"} {
				if s := obj(m[f]); s != nil {
					b.use(o, opsText1(s["name"]), opsSecretUse{How: "the storage's password for volume " + name, Path: p + "." + k + "." + f + ".name"})
				}
			}
			if n := opsText1(m["secretName"]); n != "" {
				b.use(o, n, opsSecretUse{How: "the storage's password for volume " + name, Path: p + "." + k + ".secretName"})
			}
		}
	}
	for _, kind := range []string{"initContainers", "containers"} {
		for _, ct := range list(kind) {
			cn := opsText1(ct["name"])
			p := at + "." + kind + "[name=" + cn + "]"
			for _, e := range opsList(ct["env"]) {
				if s := obj(obj(e["valueFrom"])["secretKeyRef"]); s != nil {
					b.use(o, opsText1(s["name"]), opsSecretUse{How: "variable " + opsText1(e["name"]) + " of " + cn, Key: opsText1(s["key"]), Path: p + ".env[name=" + opsText1(e["name"]) + "].valueFrom.secretKeyRef.name", Optional: yes(s)})
				}
			}
			for i, e := range opsList(ct["envFrom"]) {
				if s := obj(e["secretRef"]); s != nil {
					b.use(o, opsText1(s["name"]), opsSecretUse{How: "variables of " + cn, Path: fmt.Sprintf("%s.envFrom[%d].secretRef.name", p, i), Optional: yes(s)})
				}
			}
		}
	}
	for i, s := range list("imagePullSecrets") { // without it only a private image fails
		b.use(o, opsText1(s["name"]), opsSecretUse{How: "to pull images", Path: fmt.Sprintf("%s.imagePullSecrets[%d].name", at, i), Optional: true})
	}
}

// opsNamedSecret is a Secret that a custom resource names.
type opsNamedSecret struct{ name, path, key string }

// opsNamedSecrets walks a custom resource for fields that name a Secret. The operators write them in
// four ways: xSecretName: name; secrets: {users: name}; xSecret: {name, key}; imagePullSecrets: [{name}].
func opsNamedSecrets(v any, at string) (out []opsNamedSecret) {
	named := func(k string) bool {
		k = strings.ToLower(k)
		return strings.HasSuffix(k, "secretname") || strings.HasSuffix(k, "secretsname") || strings.HasSuffix(k, "secret") ||
			slices.Contains(crSecretNameKeys, k)
	}
	refs := func(k string) bool {
		k = strings.ToLower(k)
		return named(k) || strings.HasSuffix(k, "secretref") || strings.HasSuffix(k, "secretkeyref") || strings.HasSuffix(k, "secretkeyselector")
	}
	var walk func(v any, at, key, parent string)
	walk = func(v any, at, key, parent string) {
		switch t := v.(type) {
		case string:
			if t != "" && (named(key) || strings.EqualFold(parent, "secrets")) && opsObjName.MatchString(t) {
				out = append(out, opsNamedSecret{name: t, path: at})
			}
		case map[string]any:
			name, k := opsText1(t["name"]), opsText1(t["key"])
			cred := strings.HasSuffix(strings.ToLower(parent), "credentials") && k != "" // CloudNativePG: s3Credentials.accessKeyId
			if name != "" && (refs(key) || cred) && opsObjName.MatchString(name) {
				out = append(out, opsNamedSecret{name: name, path: at + ".name", key: k})
			}
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k], at+"."+k, k, key)
			}
		case []any:
			for i, x := range t {
				p := fmt.Sprintf("%s[%d]", at, i)
				if m, ok := x.(map[string]any); ok && strings.EqualFold(key, "imagePullSecrets") {
					if n := opsText1(m["name"]); opsObjName.MatchString(n) {
						out = append(out, opsNamedSecret{name: n, path: p + ".name"})
					}
					continue
				}
				walk(x, p, "", key)
			}
		}
	}
	walk(v, at, "", "")
	return out
}

var opsStorageOf = regexp.MustCompile(`(?i)storages\.([^.\[]+)\.|repos\[(\d+)\]|barmanObjectStore|pgbackrest`)

// opsNamedHow says in words what a field of a custom resource wants a Secret for.
func opsNamedHow(kind, p string) string {
	l := strings.ToLower(p)
	if m := opsStorageOf.FindStringSubmatch(p); m != nil {
		if m[1] != "" {
			return "backup storage " + m[1]
		}
		return "backup storage"
	}
	switch {
	case strings.EqualFold(kind, "BackupStorage"):
		return "backup storage"
	case strings.Contains(l, "imagepullsecrets"):
		return "to pull images"
	case strings.Contains(l, "ssl") || strings.Contains(l, "tls") || strings.Contains(l, "certificate"):
		return "certificates"
	case strings.Contains(l, "vault"):
		return "Vault"
	case strings.Contains(l, "encryptionkey"):
		return "encryption key"
	case strings.Contains(l, "pmm"):
		return "monitoring (PMM)"
	case strings.Contains(l, "s3"):
		return "backup storage"
	}
	return "users and passwords"
}

// opsSecretKind is what a Secret is for, from how it is used and what it is called.
var opsStoragePath = regexp.MustCompile(`^(?:spec\.)?(backup\.storages\.[^.]+)\.`)

// opsExampleStorage says whether a field belongs to a backup storage that is still the example of the
// operator's cr.yaml: nothing uses it, so nobody misses its Secret.
func opsExampleStorage(o *opsObj, path string) bool {
	m := opsStoragePath.FindStringSubmatch(path)
	if m == nil {
		return false
	}
	st, _ := o.Get("spec." + m[1]).(map[string]any)
	return st != nil && opsPlaceholder(st)
}

func opsSecretKind(r *opsSecretRow, cert bool) string {
	if cert {
		return "certificates"
	}
	best := ""
	for _, u := range r.Uses {
		k := ""
		switch {
		case strings.HasPrefix(u.How, "backup storage"):
			return "backup storage"
		case u.How == "certificates":
			return u.How
		case u.How == "to pull images":
			k = "image registry"
		case u.How == "Vault" || u.How == "encryption key" || u.How == "monitoring (PMM)" || u.How == "users and passwords":
			k = u.How
		}
		if k != "" && best == "" {
			best = k
		}
	}
	n := r.Name
	switch {
	case best != "":
		return best
	case strings.Contains(n, "ssl") || strings.Contains(n, "tls") || strings.HasSuffix(n, "-cert") || strings.HasSuffix(n, "-certs"):
		return "certificates"
	case strings.Contains(n, "backup") || strings.Contains(n, "pgbackrest") || strings.Contains(n, "s3"):
		return "backup storage"
	case strings.Contains(n, "vault"):
		return "Vault"
	case strings.Contains(n, "env-vars") || strings.Contains(n, "log-collector"):
		return "environment"
	case strings.HasSuffix(n, "-mysql-init"):
		return "SQL for the first start"
	case strings.Contains(n, "pmm"):
		return "monitoring (PMM)"
	case strings.Contains(n, "encryption"):
		return "encryption key"
	case strings.Contains(n, "users") || strings.Contains(n, "secrets") || strings.Contains(n, "pguser") || strings.HasPrefix(n, "internal-") ||
		strings.HasSuffix(n, "-pgbouncer") || strings.HasSuffix(n, "-app") || strings.HasSuffix(n, "-superuser"):
		return "users and passwords"
	}
	return "other"
}

func opsSecretRows(c *opsCase, certs []*opsCert) []opsSecretRow {
	b := &opsSecretBook{c: c, rows: map[string]*opsSecretRow{}, seen: map[string]bool{}}
	for _, o := range c.Kind("Pod") {
		b.podSpec(o, "spec")
	}
	// A workload speaks for itself only where none of its pods is there to do it.
	for _, o := range c.Kind("StatefulSet", "Deployment", "DaemonSet", "Job", "CronJob") {
		if o.Kind == "CronJob" {
			b.podSpec(o, "spec.jobTemplate.spec.template.spec")
			continue
		}
		if !opsHasPods(c, o) && opsDone(o) == "" {
			b.podSpec(o, "spec.template.spec")
		}
	}
	for _, o := range c.Kind("ServiceAccount") {
		for i, s := range opsList(o.Get("imagePullSecrets")) {
			b.use(o, opsText1(s["name"]), opsSecretUse{How: "to pull images", Path: fmt.Sprintf("imagePullSecrets[%d].name", i), Optional: true})
		}
	}
	for _, o := range c.Kind("Ingress") {
		for i, t := range opsList(o.Get("spec.tls")) {
			b.use(o, opsText1(t["secretName"]), opsSecretUse{How: "certificates", Path: fmt.Sprintf("spec.tls[%d].secretName", i)})
		}
	}
	for _, o := range c.Objs {
		g := k8sGroupOf(o.k3dRawItem)
		if len(k8sManagedGroups[g]) == 0 {
			continue
		}
		if g == "cert-manager.io" {
			if o.Kind == "Certificate" {
				b.use(o, o.Str("spec.secretName"), opsSecretUse{How: "cert-manager writes it", Path: "spec.secretName", Optional: true})
			}
			if s := o.Str("spec.ca.secretName"); s != "" {
				b.use(o, s, opsSecretUse{How: "certificates", Path: "spec.ca.secretName"})
			}
			continue
		}
		found := opsNamedSecrets(o.Get("spec"), "spec")
		if k := strings.ToLower(o.Kind); strings.HasSuffix(k, "backup") || strings.HasSuffix(k, "restore") {
			found = append(found, opsNamedSecrets(o.Get("status"), "status")...)
		}
		for _, n := range found {
			b.use(o, n.name, opsSecretUse{How: opsNamedHow(o.Kind, n.path), Key: n.key, Path: n.path, Optional: strings.Contains(strings.ToLower(n.path), "vaultsecretname") || strings.Contains(n.path, "imagePullSecrets") || opsExampleStorage(o, n.path)})
		}
	}
	isCert := map[string]*opsCert{}
	for _, x := range certs {
		k := x.ns + "/" + x.secret
		if isCert[k] == nil {
			isCert[k] = x
		}
		if b.rows[k] == nil && !k8sSystemNS(x.ns) && !isSystemNamespace(x.ns) { // nobody in the capture uses it
			b.rows[k] = &opsSecretRow{NS: x.ns, Name: x.secret, UsedBy: []opsRef{}, Uses: []opsSecretUse{}, NoKeys: []string{}}
		}
	}
	ev := opsSecretEvidence(c)
	out := []opsSecretRow{}
	for k, r := range b.rows {
		r.Kind = opsSecretKind(r, isCert[k] != nil)
		r.Optional = len(r.Uses) > 0 && !slices.ContainsFunc(r.Uses, func(u opsSecretUse) bool { return !u.Optional })
		for i := 0; i < len(r.UsedBy) && r.Cluster == ""; i++ {
			r.Cluster = c.ClusterOf(&r.UsedBy[i])
		}
		if r.Cluster == "" {
			r.Cluster = opsClusterNamed(c, &opsRef{Kind: "Secret", NS: r.NS, Name: r.Name})
		}
		opsSecretState(c, r, isCert[k], ev)
		out = append(out, *r)
	}
	rank := map[string]int{"bad": 0, "warn": 1, "none": 2, "good": 3}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Tone] != rank[b.Tone] {
			return rank[a.Tone] < rank[b.Tone]
		}
		if a.Optional != b.Optional {
			return !a.Optional
		}
		return a.NS+"/"+a.Name < b.NS+"/"+b.Name
	})
	return out
}

func opsHasPods(c *opsCase, o *opsObj) bool {
	return opsMemo(c, "podowners", func() map[string]bool {
		out := map[string]bool{}
		for _, p := range c.Kind("Pod") {
			for x, n := p.k3dRawItem, 0; x != nil && n < 4; n++ {
				var up *k3dRawItem
				for _, r := range x.Metadata.OwnerReferences {
					out[strings.ToLower(r.Kind)+"/"+p.Metadata.Namespace+"/"+r.Name] = true
					up = c.Moment.find(r.Kind, p.Metadata.Namespace, r.Name)
				}
				x = up
			}
		}
		return out
	})[strings.ToLower(o.Kind)+"/"+o.Metadata.Namespace+"/"+o.Metadata.Name]
}

// opsDone is how a Job ended: "Complete", "Failed", "" while it has not.
func opsDone(o *opsObj) string {
	for _, k := range []string{"Complete", "Failed"} {
		if o.Kind == "Job" && o.Str("status.conditions[type="+k+"].status") == "True" {
			return k
		}
	}
	return ""
}

// ---------------------------------------------------------------- is it there

// opsSecretProof is the newest word of the capture on Secrets, by "<ns>/<name>".
type opsSecretProof struct {
	gone   map[string]opsSaid // an event or a waiting container says it is not there
	noKey  map[string][]opsSaid
	there  map[string]opsSaid            // a container has started that cannot start without it
	listed map[string]map[string]*opsObj // namespace → its Secrets, where the capture lists them whole
	once   map[string]opsSaid            // some object's status spoke of it as missing, at a time unknown
}

type opsSaid struct {
	at   int64
	text string
	key  string
	cite opsCite
	now  bool // a container's state: so at the capture
}

func (p *opsSecretProof) say(m map[string]opsSaid, k string, s opsSaid) {
	if old, ok := m[k]; !ok || s.now && !old.now || s.now == old.now && s.at > old.at {
		m[k] = s
	}
}

func opsSecretEvidence(c *opsCase) *opsSecretProof {
	p := &opsSecretProof{gone: map[string]opsSaid{}, noKey: map[string][]opsSaid{}, there: map[string]opsSaid{}, listed: map[string]map[string]*opsObj{}, once: map[string]opsSaid{}}
	read := func(ns, msg string, s opsSaid, volume func(string) string) {
		if m := whyKeyRe.FindStringSubmatch(msg); m != nil && whyDataKind(m[2]) == "Secret" {
			name := strings.TrimRight(m[3], ".,")
			s.key = m[1]
			k := ns + "/" + name[strings.LastIndex(name, "/")+1:]
			p.noKey[k] = append(p.noKey[k], s)
			return
		}
		if m := whyKeyRefRe.FindStringSubmatch(msg); m != nil && strings.EqualFold(m[1], "secret") {
			if v := whyVolumeRe.FindStringSubmatch(msg); v != nil {
				if name := volume(v[1]); name != "" {
					s.key = m[2]
					p.noKey[ns+"/"+name] = append(p.noKey[ns+"/"+name], s)
				}
			}
			return
		}
		for _, m := range whyMissingRe.FindAllStringSubmatch(msg, -1) {
			if whyDataKind(m[1]) == "Secret" {
				p.say(p.gone, ns+"/"+m[2], s)
			}
		}
	}
	for _, o := range c.Kind("Pod") {
		ns := o.Metadata.Namespace
		volume := func(v string) string { return o.Str("spec.volumes[name=" + v + "].secret.secretName") }
		first := int64(0) // when its first container began: every mount was there by then
		started := map[string]int64{}
		for _, kind := range []string{"initContainerStatuses", "containerStatuses"} {
			for _, st := range opsList(o.Get("status." + kind)) {
				name := opsText1(st["name"])
				at := "status." + kind + "[name=" + name + "]"
				if msg := o.Str(at + ".state.waiting.message"); msg != "" {
					read(ns, msg, opsSaid{now: true, at: c.At.UnixMilli(), text: "Container " + name + " of " + o.Metadata.Name + " waits for it", cite: c.Cite(o, at+".state.waiting.message", "The container cannot be made without it")}, volume)
				}
				for _, s := range []string{".state.running.startedAt", ".state.terminated.startedAt", ".lastState.terminated.startedAt"} {
					if t := opsMS(o.Str(at + s)); t > 0 {
						started[name] = max(started[name], t)
						if first == 0 || t < first {
							first = t
						}
					}
				}
			}
		}
		b := &opsSecretBook{c: c, rows: map[string]*opsSecretRow{}, seen: map[string]bool{}}
		b.podSpec(o, "spec")
		for k, r := range b.rows {
			for _, u := range r.Uses {
				t := first
				if i := strings.LastIndex(u.How, " of "); strings.HasPrefix(u.How, "variable") && i > 0 {
					t = started[u.How[i+4:]]
				}
				if u.Optional || t == 0 {
					continue
				}
				if old := p.there[k]; t > old.at { // cited only when it is used: a cite reads the file
					p.there[k] = opsSaid{at: t, text: o.Metadata.Name, key: u.Path, cite: opsCite{Obj: o.Ref()}}
				}
			}
		}
	}
	for _, e := range c.Moment.Events {
		if !strings.Contains(e.Message, "ecret") {
			continue
		}
		volume := func(string) string { return "" }
		if o := c.Obj("Pod", e.Namespace, e.Name); o != nil && e.Kind == "Pod" {
			volume = func(v string) string { return o.Str("spec.volumes[name=" + v + "].secret.secretName") }
		}
		if whyMissingRe.MatchString(e.Message) || whyKeyRe.MatchString(e.Message) || whyKeyRefRe.MatchString(e.Message) {
			at := opsMS(firstNonEmpty(e.Last, e.First))
			read(e.Namespace, e.Message, opsSaid{at: at, text: "The last word on it is an event of " + e.Kind + " " + e.Name + ", which could not find it", cite: c.CiteEvent(e, "An event says that it is not found")}, volume)
		}
	}
	for _, o := range c.Objs {
		if len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 {
			continue
		}
		for _, f := range []string{"status.message", "status.error", "status.stateDescription", "status.comments", "status.reason"} {
			if msg := o.Str(f); whyMissingRe.MatchString(msg) {
				for _, m := range whyMissingRe.FindAllStringSubmatch(msg, -1) {
					if whyDataKind(m[1]) == "Secret" {
						p.once[o.Metadata.Namespace+"/"+m[2]] = opsSaid{text: o.Kind + " " + o.Metadata.Name, cite: c.Cite(o, f, "Its status says that the Secret was not found")}
					}
				}
			}
		}
	}
	for _, o := range c.Kind("Secret") {
		ns := o.Metadata.Namespace
		if p.listed[ns] == nil {
			p.listed[ns] = map[string]*opsObj{}
		}
		p.listed[ns][o.Metadata.Name] = o
	}
	return p
}

// opsWhole says whether the Secrets listed for a namespace can be all of them: none is missing that a
// running container shows to be there.
func (p *opsSecretProof) whole(ns string) bool {
	l := p.listed[ns]
	if len(l) == 0 {
		return false
	}
	for k := range p.there {
		if n, name, _ := strings.Cut(k, "/"); n == ns && l[name] == nil {
			return false
		}
	}
	return true
}

func opsSecretState(c *opsCase, r *opsSecretRow, cert *opsCert, p *opsSecretProof) {
	k := r.NS + "/" + r.Name
	x := opsMemo(c, "extra", func() *opsExtra { return opsExtraOf(c.Files) })
	r.State, r.Tone = "unknown", "none"
	there, been := p.there[k]
	gone, said := p.gone[k]
	present := func(why string, cites ...opsCite) { r.State, r.Tone, r.Why, r.Cites = "present", "good", why, cites }
	absent := func(why string, cites ...opsCite) {
		r.State, r.Tone, r.Why, r.Cites = "absent", "bad", why, cites
		if r.Optional {
			r.Tone, r.Why = "none", why+" Everything that names it can do without it."
		}
	}
	started := func() opsCite {
		o := c.ByRef(there.cite.Obj)
		ct := c.Cite(o, there.key, "Pod "+there.text+" needs it to start, and has started")
		ct.At = there.at
		return ct
	}
	obj := p.listed[r.NS][r.Name]
	key := x.Secret(r.NS, r.Name)
	switch {
	case obj != nil:
		present("The capture lists it.", c.Cite(obj, "metadata.name", "It is listed"))
	case key != nil:
		present("DBCanvas listed the namespace's Secrets when it took the capture, and it is among them.", c.CiteText(opsExtraDir+"secrets.json", `"`+r.Name+`"`, "It is listed"))
	case x.Read(opsStepSecrets, r.NS):
		absent("DBCanvas listed the namespace's Secrets when it took the capture, and it is not among them.", opsCite{Claim: "It is not in the list of the namespace's Secrets", File: opsExtraDir + "secrets.json"})
	case p.whole(r.NS):
		absent("The capture lists the namespace's Secrets, and it is not among them.")
	case said && (gone.now || !been || gone.at > there.at) && !(cert != nil && !gone.now):
		absent(gone.text+".", gone.cite)
		r.At = gone.at
	case cert != nil:
		present("Its certificate is in the capture.", c.CiteLine(cert.file, cert.line, "Certificate:", "Its certificate is in the capture"))
	case been:
		present("Pod "+there.text+" needs it to start, and has started.", started())
		r.At = there.at
	default:
		r.Why = "The capture does not list Secrets, and nothing in it says whether this one is there."
		if s, ok := p.once[k]; ok {
			r.Why = "The status of " + s.text + " says that it was not found. When that was is not written, so it can be there now."
			r.Cites, r.Tone = []opsCite{s.cite}, "warn"
		}
	}
	if r.State == "present" && said {
		ct := gone.cite
		ct.Claim = "It was not there at first"
		r.Cites = append(r.Cites, ct)
	}
	// A key that is asked for and is not in it.
	keys := map[string]bool{}
	if key != nil {
		for _, s := range key.Keys {
			keys[s] = true
		}
		for _, u := range r.Uses {
			if u.Key != "" && !keys[u.Key] && !u.Optional && !slices.Contains(r.NoKeys, u.Key) {
				r.NoKeys = append(r.NoKeys, u.Key)
				if o := c.ByRef(&u.Obj); o != nil {
					r.Cites = append(r.Cites, c.Cite(o, u.Path, u.Obj.Kind+" "+u.Obj.Name+" asks for key "+u.Key))
				}
			}
		}
	}
	for _, s := range p.noKey[k] {
		if slices.Contains(r.NoKeys, s.key) || key != nil && keys[s.key] || !s.now && been && there.at >= s.at || r.State == "absent" {
			continue
		}
		r.NoKeys = append(r.NoKeys, s.key)
		if r.State != "present" {
			present("It is there: a key in it was looked for.")
		}
		s.cite.Claim = "It has no key " + s.key
		r.Cites = append(r.Cites, s.cite)
	}
	if len(r.NoKeys) > 0 && r.State == "present" {
		sort.Strings(r.NoKeys)
		r.Tone = "bad"
		r.Why = "It is there and has no " + plural(len(r.NoKeys), "key ", "keys ") + joinAnd(r.NoKeys) + ", which is asked for by name."
	}
}
