package main

// The check for settings that are not as the configuration file has them, on one server. It is the
// reading Across members makes of each member (dexFileNotes), so both say the same words.
//
// The files are read in the server's own container or pod, which a statement cannot do: this check
// needs the node as well as the connection, and is given it by its context (dexCheckOn).

import (
	"context"
	"sort"
	"strings"
)

// dexCheckNode is the node behind the connection a check runs on, carried by its context.
type dexCheckNode struct {
	a *App
	t dexTarget
}

type dexCheckNodeKey struct{}

func (a *App) dexCheckOn(ctx context.Context, t dexTarget) context.Context {
	return context.WithValue(ctx, dexCheckNodeKey{}, dexCheckNode{a, t})
}

// dexCheckWhy is a reason why a check has no answer here, which is not an error of the server.
type dexCheckWhy string

func (w dexCheckWhy) Error() string { return string(w) }

// dexConfigFileCheck lists the settings that differ from the files, each with what it means.
func dexConfigFileCheck(ctx context.Context, ad dexAdapter, _ string) (dexResultSet, error) {
	out := dexTableSet("name", "value", "finding", "files")
	n, ok := ctx.Value(dexCheckNodeKey{}).(dexCheckNode)
	if !ok {
		return out, dexCheckWhy("This check reads files on the server's node, and there is none behind this connection.")
	}
	t, who := n.t, ""
	// Behind a proxy or a balancer the files are those of the member that answers.
	if dexThroughProxy(t) {
		at := dexServerOf(ctx, ad)
		if t, ok = n.a.dexOnServer(ctx, t, at); !ok {
			return out, dexCheckWhy("The server behind this connection is not a node DBCanvas can reach directly. Run this check on one member's own connection.")
		}
		// Read on that member's own connection: the proxy may send the next statement elsewhere.
		m, err := n.a.dexOpen(ctx, t)
		if err != nil {
			return out, err
		}
		defer m.Close()
		ad, who = m, t.Conn.Label+": "
	}
	facts, dynamic, notes, err := dexReadSettings(ctx, ad, t.Conn.Engine)
	if err != nil {
		return out, err
	}
	read, _ := n.a.dexFileNotes(ctx, t, ad, facts, dynamic, notes)
	if read.Why != "" {
		return out, dexCheckWhy(read.Why)
	}
	files := who + strings.Join(read.Files, ", ")
	value := map[string]string{}
	for _, f := range facts {
		value[f.Name] = f.Val
	}
	names := make([]string, 0, len(notes))
	for name := range notes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		v := dexHideIn(value[name])
		if dexSecretSetting(name) && v != "" {
			v = dexMask
		}
		if len(v) > 500 {
			v = v[:500] + "…"
		}
		out.Rows = append(out.Rows, []any{name, v, notes[name], files})
	}
	out.RowCount = len(out.Rows)
	return out, nil
}
