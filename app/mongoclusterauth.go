package main

import (
	"context"
	"fmt"
	"strings"
)

// Logins for the Percona Server for MongoDB cluster frames (Type=="psmrs" | "psmdb").
//
// The fields are the standalone PSMDB node's, with the same JSON names, set once on the
// frame and written into every member. A standalone gets its directory settings after it
// is running, with a restart (dbauth.go); a cluster gets them in mongod.conf and
// mongos.conf BEFORE the first start, so no member is restarted after the set has formed.
//
//   - LDAP: a security.ldap block on every mongod and on mongos, and PLAIN among the
//     authentication mechanisms.
//   - Kerberos: a mongodb/<fqdn> principal and keytab per member (mongos included — clients
//     of a sharded cluster authenticate to the router), minted on the stack's Samba AD DC,
//     with GSSAPI among the mechanisms and saslHostName set to the member's FQDN.
//
// The accounts themselves are $external users. A replica set replicates them from its
// primary; a sharded cluster keeps them on the config replica set, which mongos reads.

// mongoAuthFrameType reports whether a frame type takes these logins from its frame.
func mongoAuthFrameType(t string) bool { return t == "psmrs" || t == "psmdb" }

// mongoMemberAuth is what one member has staged before its first start.
type mongoMemberAuth struct {
	Security string // lines for inside the `security:` block (security.ldap)
	Keytab   []byte // Kerberos keytab for mongodb/<fqdn>; nil without Kerberos
	Krb5     []byte // the Samba DC's krb5.conf
}

// mongoFrameAuth is a frame's resolved logins: the directory, and each member's keytab.
type mongoFrameAuth struct {
	ldapOn, krbOn bool
	ldap, samba   dirInfo
	fqdns         map[string]string // node id → FQDN
	keytabs       map[string][]byte // node id → keytab
	krb5          []byte
}

// on reports whether the frame carries any login this file configures.
func (fa *mongoFrameAuth) on() bool { return fa != nil && (fa.ldapOn || fa.krbOn) }

// resolveMongoFrameAuth waits for the frame's directory and mints a keytab per member. It
// runs once, before the members are prepared in parallel: the Samba DC exports each keytab
// through one scratch file, so the keytabs are minted one after the other here.
func (a *App) resolveMongoFrameAuth(ctx context.Context, st Stack, frame designFrame, doc designDoc, members []designNode, hosts map[string]string, domain string, logln func(string)) (*mongoFrameAuth, error) {
	fa := &mongoFrameAuth{fqdns: map[string]string{}, keytabs: map[string][]byte{}}
	if !mongoAuthFrameType(frame.Type) || !(frame.LdapAuth || frame.KerberosAuth) {
		return fa, nil
	}
	for _, n := range members {
		fa.fqdns[n.ID] = fqdnOf(hosts[n.ID], domain)
	}
	if frame.LdapAuth {
		d, err := a.resolveDirectory(ctx, st, doc, frame.LdapDirNodeID)
		if err != nil {
			return nil, fmt.Errorf("directory: %w", err)
		}
		fa.ldap, fa.ldapOn = d, true
		logln("LDAP directory: " + d.FQDN)
	}
	if frame.KerberosAuth {
		sid := sambaNodeID(doc)
		if sid == "" {
			return nil, fmt.Errorf("Kerberos requires a Samba AD DC node in the stack")
		}
		s, err := a.resolveDirectory(ctx, st, doc, sid)
		if err != nil {
			return nil, fmt.Errorf("kerberos directory: %w", err)
		}
		fa.samba, fa.krbOn = s, true
		for _, n := range members {
			keytab, krb5, err := a.mintKeytab(ctx, s.ContainerID, "mongodb", fa.fqdns[n.ID])
			if err != nil {
				return nil, fmt.Errorf("kerberos keytab for %s: %w", fa.fqdns[n.ID], err)
			}
			fa.keytabs[n.ID], fa.krb5 = keytab, krb5
		}
		logln(fmt.Sprintf("minted %d mongodb/<fqdn> keytabs on the Samba DC (realm %s)", len(members), s.Realm))
	}
	return fa, nil
}

// member returns what to stage on one member, or nil when the frame has no such login.
func (fa *mongoFrameAuth) member(nodeID string) *mongoMemberAuth {
	if !fa.on() {
		return nil
	}
	m := &mongoMemberAuth{}
	if fa.ldapOn {
		m.Security = mongoLDAPBlock(fa.ldap)
	}
	if fa.krbOn {
		m.Keytab, m.Krb5 = fa.keytabs[nodeID], fa.krb5
	}
	return m
}

// setParams renders the member's setParameter block: both SCRAM mechanisms (the admin, PMM,
// PBM and panel accounts keep them), PLAIN for LDAP, GSSAPI and saslHostName for Kerberos.
// It is "" when the frame has no such login, and the caller keeps its own block then.
// mongod.conf holds one setParameter key, so this one replaces the SCRAM-only block rather
// than joining it (mergeSetParams would repeat authenticationMechanisms).
func (fa *mongoFrameAuth) setParams(nodeID string) string {
	if !fa.on() {
		return ""
	}
	return mongoAuthSetParameter(fa.ldapOn, fa.krbOn, fa.fqdns[nodeID])
}

// mongoAuthSetParameter is the block setParams renders, from plain values.
func mongoAuthSetParameter(ldap, kerberos bool, fqdn string) string {
	mechs := []string{"SCRAM-SHA-1", "SCRAM-SHA-256"}
	if ldap {
		mechs = append(mechs, "PLAIN")
	}
	if kerberos {
		mechs = append(mechs, "GSSAPI")
	}
	var b strings.Builder
	b.WriteString("setParameter:\n")
	fmt.Fprintf(&b, "  authenticationMechanisms: %s\n", strings.Join(mechs, ","))
	if kerberos {
		// mongod otherwise builds its acceptor principal from the short hostname.
		fmt.Fprintf(&b, "  saslHostName: %s\n", fqdn)
	}
	return b.String()
}

// info is the summary the manager's Directory Login tab renders on a member. loginFQDN is
// the host its commands connect to. scope says where an account is created: "replset" (the
// replica set's primary, which replicates it) or "mongos" (through the router, named by
// routerFQDN, which keeps it on the config replica set).
func (fa *mongoFrameAuth) info(loginFQDN, scope, routerFQDN string) dirAuthInfo {
	return dirAuthInfo{Enabled: true, Ldap: fa.ldapOn, Kerberos: fa.krbOn,
		DirType: fa.ldap.Type, DirFQDN: fa.ldap.FQDN, NodeFQDN: loginFQDN,
		Realm: fa.samba.Realm, UserAttr: fa.ldap.UserAttr, Scope: scope, PrimaryFQDN: routerFQDN}
}

// mongoLDAPBlock renders security.ldap for mongod.conf and mongos.conf: a simple bind as
// the directory's service account, and a search that maps the login name to its DN.
func mongoLDAPBlock(d dirInfo) string {
	var b strings.Builder
	b.WriteString("  ldap:\n")
	fmt.Fprintf(&b, "    servers: %q\n", d.FQDN)
	b.WriteString("    transportSecurity: none\n")
	b.WriteString("    bind:\n")
	fmt.Fprintf(&b, "      queryUser: %q\n", d.BindDN)
	fmt.Fprintf(&b, "      queryPassword: %q\n", d.BindPW)
	fmt.Fprintf(&b, "    userToDNMapping: '[{match: \"(.+)\", ldapQuery: \"%s??sub?(%s={0})\"}]'\n", d.BaseDN, d.UserAttr)
	return b.String()
}

// mongoStageKerberos puts a member's keytab and krb5.conf in place and points unit ("mongod"
// or "mongos") at the keytab, before that unit's first start.
func (a *App) mongoStageKerberos(ctx context.Context, containerID, unit string, m *mongoMemberAuth, pr *pxcProg) error {
	if m == nil || len(m.Keytab) == 0 {
		return nil
	}
	if err := a.engCtx(ctx).PutArchive(ctx, containerID, "/etc", tarFiles(map[string]fileEntry{"dbcanvas.krb5.conf": {0o644, 0, m.Krb5}})); err != nil {
		return fmt.Errorf("stage krb5.conf: %w", err)
	}
	if err := a.engCtx(ctx).PutArchive(ctx, containerID, "/tmp", tarFiles(map[string]fileEntry{"dbcanvas.keytab": {0o600, 0, m.Keytab}})); err != nil {
		return fmt.Errorf("stage keytab: %w", err)
	}
	if err := a.runStep(ctx, containerID, mongoKerberosStageScript, []string{"UNIT=" + unit, "KEYTAB=" + mongoKeytabPath}, pr.logln); err != nil {
		return err
	}
	pr.logln("Kerberos keytab staged for " + unit)
	return nil
}

// mongoKeytabPath is where a MongoDB node's keytab lives, standalone or member.
const mongoKeytabPath = "/etc/mongod.keytab"

// mongoKerberosStageScript installs the GSSAPI SASL plugin and the Kerberos client tools,
// moves the staged keytab and krb5.conf into place and sets KRB5_KTNAME for $UNIT. The
// plugin is required: a server told to offer GSSAPI without it does not start.
const mongoKerberosStageScript = `set -e
if command -v apt-get >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get install -y -qq libsasl2-modules-gssapi-mit >/dev/null 2>&1 ||
    { apt-get update -qq >/dev/null 2>&1; apt-get install -y -qq libsasl2-modules-gssapi-mit >/dev/null 2>&1; } ||
    { echo "could not install libsasl2-modules-gssapi-mit" >&2; exit 1; }
else
  microdnf install -y cyrus-sasl-gssapi krb5-libs >/dev/null 2>&1 || dnf install -y cyrus-sasl-gssapi krb5-libs >/dev/null 2>&1 ||
    { echo "could not install cyrus-sasl-gssapi" >&2; exit 1; }
fi
` + krb5ClientInstall + `
id mongod >/dev/null 2>&1 || useradd -r -s /sbin/nologin mongod 2>/dev/null || true
mv -f /tmp/dbcanvas.keytab "$KEYTAB"; chown mongod "$KEYTAB" 2>/dev/null || true; chmod 600 "$KEYTAB"
mv -f /etc/dbcanvas.krb5.conf /etc/krb5.conf
mkdir -p /etc/systemd/system/$UNIT.service.d
printf "[Service]\nEnvironment=KRB5_KTNAME=%s\n" "$KEYTAB" > /etc/systemd/system/$UNIT.service.d/dbcanvas-krb5.conf
systemctl daemon-reload
echo "Kerberos: $KEYTAB for $UNIT"`

// mongoFrameAuthIssues validates a MongoDB cluster frame's directory logins: a directory
// picked for LDAP, and a Samba AD DC in the stack for Kerberos.
func mongoFrameAuthIssues(f designFrame, dirNodes map[string]string) []issue {
	if !mongoAuthFrameType(f.Type) {
		return nil
	}
	label := mongoFrameLabel(f)
	var out []issue
	if f.LdapAuth {
		if _, ok := dirNodes[f.LdapDirNodeID]; !ok {
			out = append(out, issue{Level: "error", Message: label + " has LDAP integration enabled but no directory is selected — add an Intranet or Samba AD DC node and pick it"})
		}
	}
	if f.KerberosAuth {
		hasSamba := false
		for _, t := range dirNodes {
			if t == "sambaad" {
				hasSamba = true
			}
		}
		if !hasSamba {
			out = append(out, issue{Level: "error", Message: label + " has Kerberos enabled, which requires a Samba AD DC node — add a Samba AD DC node or turn off Kerberos"})
		}
	}
	return out
}

// mongoFrameLabel names a MongoDB frame the way the other validation messages do.
func mongoFrameLabel(f designFrame) string {
	if f.Type == "psmrs" {
		return "PS MongoDB replica set " + f.Label
	}
	return "PS MongoDB cluster " + f.Label
}
