package main

import (
	"encoding/json"
)

// aio_secrets.go — the passwords of an All-in-One node's instances.
//
// Every instance is given the node password of its product, as every other node is, and the
// node records the set it was built with. What the provisioners use, what the tools sign in
// with and what the pages show is that record, so changing a setting afterwards does not make
// any of them wrong.

// aioSecrets is what an All-in-One node records. The MySQL family's accounts, which its proxies
// and Orchestrator use too, keep the keys a MySQL node has. The other products have keys of
// their own: adminPassword is MySQL's, and MongoDB's admin has another password.
//
// A key is "" on a node deployed before it was recorded.
type aioSecrets struct {
	pxcSecrets
	PGSuperUser        string `json:"pgSuperUser,omitempty"`
	PGSuperPassword    string `json:"pgSuperPassword,omitempty"`
	PGReplUser         string `json:"pgReplUser,omitempty"`
	PGReplPassword     string `json:"pgReplPassword,omitempty"`
	MongoAdminUser     string `json:"mongoAdminUser,omitempty"`
	MongoAdminPassword string `json:"mongoAdminPassword,omitempty"`
	ValkeyPassword     string `json:"valkeyPassword,omitempty"`
}

// aioFamilySecrets is the set a new All-in-One node is built with, from the node passwords.
func aioFamilySecrets() aioSecrets {
	s := aioSecrets{pxcSecrets: mysqlFamilySecrets()}
	s.fill(nil)
	return s
}

// fill takes the other products' passwords from the settings where none is recorded, leaving
// out the families in keep.
func (s *aioSecrets) fill(keep map[string]bool) {
	if s.PGSuperPassword == "" && !keep[famPG] {
		pg := pgFamilySecrets()
		s.PGSuperUser, s.PGSuperPassword = pg.Super(), pg.SuperPassword
		s.PGReplUser, s.PGReplPassword = pg.ReplUser, pg.ReplPassword
	}
	if s.MongoAdminPassword == "" && !keep[famMongo] {
		s.MongoAdminUser, s.MongoAdminPassword = "admin", aioMongoAdminPassword()
	}
	if s.ValkeyPassword == "" && !keep[famValkey] {
		s.ValkeyPassword = valkeyFamilySecrets().Password
	}
}

// aioSecretsOf is what a node's deployment recorded.
func aioSecretsOf(dep Deployment) aioSecrets {
	var s aioSecrets
	json.Unmarshal(dep.Secrets, &s)
	return s
}

// aioKeptSecrets is the set for a deploy into a container that is already there. Its instances
// have the passwords recorded for it, and an added one gets the same: they share the node's
// /root/.my.cnf and its MongoDB key file, a new member joins its cluster with the cluster's
// passwords, and one set for the node is what the pages show.
//
// A product the older record has no password for is recorded now, unless instances of it are
// already running: what those were given is not known, so they stay unrecorded.
func aioKeptSecrets(prev Deployment) aioSecrets {
	s := aioSecretsOf(prev)
	if s.RootPassword == "" { // nothing was recorded, so nothing was built
		return aioFamilySecrets()
	}
	built := map[string]bool{}
	for _, m := range aioRuntimeInstances(prev) {
		if m.Ready {
			built[m.Family] = true
		}
	}
	s.fill(built)
	return s
}

// pg is the PostgreSQL instances' accounts, and whether they were recorded. Without a record
// they are the settings'.
func (s aioSecrets) pg() (pgSecrets, bool) {
	if s.PGSuperPassword == "" {
		return pgFamilySecrets(), false
	}
	return pgSecrets{SuperUser: s.PGSuperUser, SuperPassword: s.PGSuperPassword,
		ReplUser: s.PGReplUser, ReplPassword: s.PGReplPassword}, true
}

// mongoAdmin is the MongoDB instances' root account, and whether it was recorded.
func (s aioSecrets) mongoAdmin() (user, pass string, recorded bool) {
	if s.MongoAdminPassword == "" {
		return "admin", aioMongoAdminPassword(), false
	}
	return firstNonEmpty(s.MongoAdminUser, "admin"), s.MongoAdminPassword, true
}

// valkey is the password of the Valkey instances' default user, and whether it was recorded.
func (s aioSecrets) valkey() (pass string, recorded bool) {
	if s.ValkeyPassword == "" {
		return valkeyFamilySecrets().Password, false
	}
	return s.ValkeyPassword, true
}

// pmmAccount is the password of the 'pmm' account aioRegisterPMM makes. A node deployed before
// that password was recorded gave it the monitor account's.
func (s aioSecrets) pmmAccount() string {
	return firstNonEmpty(s.PMMPassword, s.MonitorPassword, pmmAccountPassword(""))
}

// aioAnyFresh tells whether this deploy builds any of these members. A cluster that is already
// up is not initiated again.
func aioAnyFresh(members []aioInstanceRuntime, fresh map[string]bool) bool {
	for _, m := range members {
		if fresh[m.Inst] {
			return true
		}
	}
	return false
}
