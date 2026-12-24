package main

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
)

// opslogcollector.go: the database's log as the operators' log collector (Fluent Bit) prints it. Newer
// operators send the server's log to a file, and a sidecar called "logs" writes every line of it to
// its own output as {"log": "…", "file": "/var/lib/mysql/log/mysqld-error.log"}. In a capture that is
// <pod>/logs.log, and for MySQL, MongoDB and PostgreSQL it is the only place the server's log is.

// opCollectedLog is a container's log as the classifiers read it: for the log collector's, the server's
// own lines, taken out of their JSON. Every line keeps its number; what is not the server's is empty.
func opCollectedLog(f opFiles, name string) []byte {
	data := f[name]
	if path.Base(name) != "logs.log" || !bytes.Contains(data, []byte(`"log":`)) {
		return data
	}
	for other := range f { // PXC's server log is in the capture as a file of its own: not twice
		if strings.HasPrefix(other, path.Dir(name)+"/") && path.Base(other) == "mysqld-error.log" {
			return data
		}
	}
	var out bytes.Buffer
	out.Grow(len(data))
	kept := false
	for line := range bytes.Lines(data) {
		var l struct{ Log, File string }
		if line[0] == '{' && json.Unmarshal(line, &l) == nil && opServerLog(l.File) {
			out.WriteString(strings.ReplaceAll(strings.TrimRight(l.Log, "\r\n"), "\n", " "))
			kept = true
		}
		out.WriteByte('\n')
	}
	if !kept {
		return data
	}
	return out.Bytes()
}

func opServerLog(file string) bool {
	b := path.Base(file)
	return b == "mysqld-error.log" || b == "mongod.log" || b == "mongos.log" || strings.HasPrefix(b, "postgresql") && strings.HasSuffix(b, ".log")
}
