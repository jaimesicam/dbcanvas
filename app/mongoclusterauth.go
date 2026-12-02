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
//   - Keycloak OIDC: MONGODB-OIDC among the mechanisms and the realm as the identity
//     provider (oidcIdentityProviders), on every mongod and on mongos. The realm, client,
//     groups and sample users are created on Keycloak once the cluster is up, and the
//     keycloak/<group> roles (or the sample $external users) where the cluster keeps its
//     users. As on the standalone node, it is not combined with LDAP or Kerberos.
//
// Encryption at rest keyed to OpenBao is the frame's too (prepareMongoFrameVault, below).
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
	oidc          *mongoFrameOIDC // nil without Keycloak OIDC
}

// mongoFrameOIDC is a frame's resolved Keycloak identity provider.
type mongoFrameOIDC struct {
	Realm, ClientID, AuthClaim string
	UseAuthClaim               bool
	Issuer                     string // https://<keycloak-fqdn>:8443/realms/<realm>
	KeycloakID, KeycloakPW     string // the Keycloak container and its admin password
}

// on reports whether the frame carries any login this file configures.
func (fa *mongoFrameAuth) on() bool { return fa != nil && (fa.ldapOn || fa.krbOn || fa.oidc != nil) }

// dirOn reports whether the frame has a directory login (LDAP or Kerberos).
func (fa *mongoFrameAuth) dirOn() bool { return fa != nil && (fa.ldapOn || fa.krbOn) }

// mongoFrameOIDCDefaults fills a frame's OIDC fields with the standalone node's defaults.
func mongoFrameOIDCDefaults(f designFrame) (realm, clientID, authClaim string) {
	return mongoOIDCDefaults(designNode{OIDCRealm: f.OIDCRealm, OIDCClientID: f.OIDCClientID, OIDCAuthClaim: f.OIDCAuthClaim})
}

// mongoFrameOIDCIssuer is the issuer a frame's members will be given, from the design: the
// linked Keycloak node's FQDN. "" when the frame has no Keycloak OIDC.
func mongoFrameOIDCIssuer(f designFrame, doc designDoc, hosts map[string]string, domain string) string {
	if !mongoAuthFrameType(f.Type) || !f.EnableOIDC {
		return ""
	}
	realm, _, _ := mongoFrameOIDCDefaults(f)
	for _, m := range doc.Nodes {
		if m.Type == "keycloak" && m.ID == f.KeycloakNodeID {
			return keycloakIssuer(fqdnOf(hosts[m.ID], domain), m.GenerateCert) + "/realms/" + realm
		}
	}
	return ""
}

// resolveMongoFrameAuth waits for the frame's directory and mints a keytab per member. It
// runs once, before the members are prepared in parallel: the Samba DC exports each keytab
// through one scratch file, so the keytabs are minted one after the other here.
func (a *App) resolveMongoFrameAuth(ctx context.Context, st Stack, frame designFrame, doc designDoc, members []designNode, hosts map[string]string, domain string, logln func(string)) (*mongoFrameAuth, error) {
	fa := &mongoFrameAuth{fqdns: map[string]string{}, keytabs: map[string][]byte{}}
	if !mongoAuthFrameType(frame.Type) || !(frame.LdapAuth || frame.KerberosAuth || frame.EnableOIDC) {
		return fa, nil
	}
	for _, n := range members {
		fa.fqdns[n.ID] = fqdnOf(hosts[n.ID], domain)
	}
	if frame.EnableOIDC {
		// The issuer is Keycloak's own host name: its --hostname fixes the token issuer to
		// that string, and mongod's configured issuer has to match it exactly.
		kcHost, kcSSL, kcID, kcPW, ok := a.waitKeycloak(ctx, st.ID, frame.KeycloakNodeID, deployTimeout())
		if !ok {
			return nil, fmt.Errorf("Keycloak node is not ready — cannot configure MONGODB-OIDC")
		}
		realm, clientID, authClaim := mongoFrameOIDCDefaults(frame)
		fa.oidc = &mongoFrameOIDC{Realm: realm, ClientID: clientID, AuthClaim: authClaim, UseAuthClaim: frame.OIDCUseAuthClaim,
			Issuer: keycloakIssuer(kcHost, kcSSL) + "/realms/" + realm, KeycloakID: kcID, KeycloakPW: kcPW}
		logln("Keycloak OIDC issuer: " + fa.oidc.Issuer)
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
	if !fa.dirOn() {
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
	if fa.oidc != nil && !fa.dirOn() {
		return mongoOIDCSetParameter(fa.oidc.Issuer, fa.oidc.ClientID, fa.oidc.AuthClaim, fa.oidc.UseAuthClaim)
	}
	return mongoAuthSetParameter(fa.ldapOn, fa.krbOn, fa.fqdns[nodeID])
}

// applyMongoFrameOIDC finishes Keycloak OIDC once the cluster is up: the keycloak/<group>
// roles, or the sample $external users, on each member in holders (the replica set's first
// member; a sharded cluster's config-server and shard primaries), then the realm, client,
// groups and sample users on Keycloak. Best effort, as on the standalone node: the cluster
// is serving, and what failed is said in the log.
func (a *App) applyMongoFrameOIDC(ctx context.Context, st Stack, fa *mongoFrameAuth, holders []designNode, sec mongoSecrets, domain string, progs map[string]*pxcProg) {
	if fa == nil || fa.oidc == nil || len(holders) == 0 {
		return
	}
	o := fa.oidc
	js, what := mongoOIDCExternalUsersJS(domain), "$external users for the sample Keycloak users"
	if o.UseAuthClaim {
		js, what = mongoOIDCRolesJS(), "OIDC group roles (keycloak/developers, keycloak/dbadmins)"
	}
	for _, h := range holders {
		pr := progs[h.ID]
		pr.phase("Configuring Keycloak OIDC", 92)
		env := []string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "USER_JS=" + js}
		if err := a.runStep(ctx, a.containerOf(st.ID, h.ID), mongoAdminEvalScript, env, pr.logln); err != nil {
			pr.logln("create " + what + " failed: " + err.Error())
		} else {
			pr.logln(what + " created")
		}
	}
	pr := progs[holders[0].ID]
	env := []string{
		"KC_ADMIN_PW=" + o.KeycloakPW, "REALM=" + o.Realm, "CLIENT_ID=" + o.ClientID, "AUTH_CLAIM=" + o.AuthClaim,
		"USE_CLAIM=" + boolWord(o.UseAuthClaim), "DOMAIN=" + domain, "SAMPLE_PW=" + sec.OIDCSamplePassword,
	}
	if err := a.runStep(ctx, o.KeycloakID, keycloakSetupScript, env, pr.logln); err != nil {
		pr.logln("Keycloak setup had issues (configure manually in the console): " + err.Error())
	} else {
		pr.logln("Keycloak realm/client/groups/users configured (realm " + o.Realm + ")")
	}
}

// boolWord is "true" or "false", as the Keycloak set-up script reads it.
func boolWord(b bool) string {
	if b {
		return "true"
	}
	return "false"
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

// mongoFrameAuthIssues validates a MongoDB cluster frame's logins: a directory picked for
// LDAP, a Samba AD DC in the stack for Kerberos, and for Keycloak OIDC an SSL Keycloak and no
// directory login beside it.
func mongoFrameAuthIssues(f designFrame, dirNodes map[string]string, keycloakIDs, keycloakSSL map[string]bool) []issue {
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
	// Keycloak OIDC, with the standalone node's rules (mongoOIDCIssues).
	if f.EnableOIDC {
		switch {
		case !keycloakIDs[f.KeycloakNodeID]:
			out = append(out, issue{Level: "error", Message: label + " has Keycloak OIDC enabled but is not linked to a Keycloak node — add a Keycloak node and select it"})
		case !keycloakSSL[f.KeycloakNodeID]:
			out = append(out, issue{Level: "error", Message: label + " uses Keycloak OIDC, which requires an HTTPS issuer — enable \"Use Intranet CA SSL\" on the Keycloak node"})
		case f.LdapAuth || f.KerberosAuth:
			out = append(out, issue{Level: "error", Message: label + " has Keycloak OIDC and directory authentication enabled — MongoDB is set up here with one or the other; turn off Keycloak SSO, or turn off LDAP and Kerberos"})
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

// prepareMongoFrameVault keys every mongod member of a frame with encryption at rest on to the
// frame's OpenBao node: a KV mount and a token of its own per member, as the standalone node
// gets (prepareMongoVault), since a master key belongs to one server. mongos stores no data and
// gets none. It runs before the members are prepared — mongod establishes encryption on an empty
// dbPath, at its first start — and records each member's vault summary for the manager.
func (a *App) prepareMongoFrameVault(ctx context.Context, st Stack, frame designFrame, members []designNode, hosts map[string]string, progs map[string]*pxcProg) (map[string]*mongoVault, error) {
	out := map[string]*mongoVault{}
	if !mongoAuthFrameType(frame.Type) || !frame.EnableVault {
		return out, nil
	}
	for _, n := range members {
		if n.Role == "mongos" {
			continue
		}
		pr := progs[n.ID]
		pr.phase("Preparing encryption keyring (OpenBao)", 10)
		// The standalone node's view of this member: its mount is mongodb-<host>.
		view := designNode{ID: n.ID, Type: "psm", Label: n.Label, OS: frame.OS, OpenBaoNodeID: frame.OpenBaoNodeID}
		mv, info, err := a.prepareMongoVault(ctx, st, view, hosts[n.ID], pr)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n.Label, err)
		}
		out[n.ID] = mv
		a.persistConfigKey(st, n.ID, "vault", info)
	}
	return out, nil
}
