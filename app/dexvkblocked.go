package main

// Valkey's blocked clients. CLIENT LIST has a client's last command by name and not its keys, and
// no command tells what a blocked client waits for. Only the Explorer's own tabs are known by what
// they sent, so there the key is named, and elsewhere it is said that the server does not tell.

import (
	"strconv"
	"strings"
)

// dexVkKeys are the keys a blocking command waits on, nil for one that waits on none or is not
// known.
func dexVkKeys(stmt string) []string {
	args, _ := dexSplitCommand(stmt)
	if len(args) < 3 {
		return nil
	}
	switch strings.ToUpper(args[0]) {
	case "BLPOP", "BRPOP", "BZPOPMIN", "BZPOPMAX": // key … timeout
		return args[1 : len(args)-1]
	case "BLMOVE", "BRPOPLPUSH": // the source; the other key is only written
		return args[1:2]
	case "BLMPOP", "BZMPOP": // timeout numkeys key …
		if n, err := strconv.Atoi(args[2]); err == nil && n > 0 && len(args) >= 3+n {
			return args[3 : 3+n]
		}
	case "XREAD", "XREADGROUP":
		for i, k := range args {
			if strings.EqualFold(k, "STREAMS") {
				rest := args[i+1:] // as many keys as ids
				return rest[:len(rest)/2]
			}
		}
	}
	return nil
}

func dexVkKeysText(stmt string) string {
	if k := dexVkKeys(stmt); len(k) > 0 {
		return strings.Join(k, " or ")
	}
	return "the key"
}

// dexVkLine is the command of a submission of several lines that the server has as cmd ("blpop",
// "config|get"), the last such one, "" when it holds none.
func dexVkLine(text, cmd string) string {
	cmd = strings.ReplaceAll(strings.ToLower(cmd), "|", " ")
	lines, err := dexValkeyLines(text)
	if err != nil {
		return ""
	}
	for i := len(lines) - 1; i >= 0; i-- {
		args, _ := dexSplitCommand(lines[i].Text)
		if have := strings.ToLower(strings.Join(args[:min(2, len(args))], " ")); have == cmd || strings.HasPrefix(have, cmd+" ") && cmd != "" {
			return lines[i].Text
		}
	}
	return ""
}

// dexVkWaitText says what a blocked client waits for. text is its whole command, "" when only its
// name is known.
func dexVkWaitText(w *actWait, cmd, text string) {
	name := strings.ToUpper(cmd)
	switch keys := dexVkKeys(text); {
	case strings.EqualFold(cmd, "wait") || strings.EqualFold(cmd, "waitaof"):
		w.Object = "the replicas to confirm (" + name + ")"
	case len(keys) > 0:
		w.Object = strings.Join(keys, " or ") + ", which another client has to write (" + name + ")"
	default:
		w.Object = "a key another client has to write (" + name + "). The server does not tell which key"
	}
}

// dexVkOwnText gives the session of an Explorer tab the command it sent, and its wait the key.
func dexVkOwnText(s *actSnapshot, x *actSession, list []*dexSession) {
	for _, ses := range list {
		if ses.ID != x.Owner.Session {
			continue
		}
		ses.mu.Lock()
		text := dexVkLine(ses.ran, x.Statement)
		ses.mu.Unlock()
		if text == "" {
			return
		}
		for i := range s.Waits {
			if s.Waits[i].Waiter == x.ID {
				dexVkWaitText(&s.Waits[i], x.Statement, text)
			}
		}
		x.Statement, x.NameOnly = dexMaskText(dexValkey, text), false
	}
}
