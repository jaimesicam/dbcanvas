package main

// Temporary until the LDAP and Kerberos decoders land (pktldap.go, pktkrb.go).
const (
	pktRoleLDAP     = "ldap"
	pktRoleLDAPS    = "ldaps"
	pktRoleKerberos = "kerberos"
	pktRoleKpasswd  = "kpasswd"
)

func pktExtraRoleLabel(role string) string {
	switch role {
	case pktRoleLDAP:
		return "LDAP"
	case pktRoleLDAPS:
		return "LDAPS"
	case pktRoleKerberos:
		return "Kerberos"
	case pktRoleKpasswd:
		return "kpasswd"
	}
	return ""
}
