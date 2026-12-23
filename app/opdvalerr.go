package main

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// opdvalerr.go: an error value as the message its Error() would give, read from memory: calling the
// method would run code in the operator. And its layers, each with the type that added it.

// opdErrText is an error as its message, masked.
func opdErrText(v dlvVariable) string {
	b := opdFollow(&v)
	if b.null {
		return ""
	}
	return opdMaskErr(opdErrRaw(&v))
}

func opdErrRaw(v *dlvVariable) string {
	s, _ := opdErrRead(v)
	return s
}

// opdErrRead gives the whole message and the layers, outermost first.
func opdErrRead(v *dlvVariable) (string, []opdNamed) {
	var layers []opdNamed
	s := opdErrMsg(v, 0, &layers)
	return s, layers
}

// Errors that are a type and nothing else.
var opdErrWords = map[string]string{
	"context.deadlineExceededError":                               "context deadline exceeded",
	"context.DeadlineExceeded":                                    "context deadline exceeded",
	"internal/poll.DeadlineExceededError":                         "i/o timeout",
	"internal/poll.errNetClosing":                                 "use of closed network connection",
	"net.timeoutError":                                            "i/o timeout",
	"net.canceledError":                                           "operation was canceled",
	"net/http.tlsHandshakeTimeoutError":                           "net/http: TLS handshake timeout",
	"crypto/x509.UnknownAuthorityError":                           "x509: certificate signed by unknown authority",
	"sigs.k8s.io/controller-runtime/pkg/cache.ErrCacheNotStarted": "the cache is not started, can not read objects",
}

// opdKnownError: concrete types that are errors, for a value that is not behind the error interface.
func opdKnownError(x *dlvVariable) bool {
	if x.Kind != dkStruct && x.Kind != dkSlice && x.Kind != dkUintptr && x.Kind != dkInterface {
		return false
	}
	t := opdTypeOf(x)
	if _, ok := opdErrWords[t]; ok {
		return true
	}
	switch t {
	case "errors.errorString", "errors.joinError", "fmt.wrapError", "fmt.wrapErrors", "net.OpError", "net.DNSError", "net/url.Error", "os.SyscallError",
		"io/fs.PathError", "syscall.Errno", "github.com/pkg/errors.withStack", "github.com/pkg/errors.withMessage", "github.com/pkg/errors.fundamental",
		"k8s.io/apimachinery/pkg/api/errors.StatusError", "k8s.io/apimachinery/pkg/util/errors.aggregate", "github.com/go-sql-driver/mysql.MySQLError",
		"go.uber.org/multierr.multiError", "sigs.k8s.io/controller-runtime/pkg/reconcile.terminalError":
		return true
	}
	return strings.HasPrefix(t, "go.mongodb.org/mongo-driver/") && strings.HasSuffix(t, "Error")
}

func opdErrMsg(v *dlvVariable, depth int, layers *[]opdNamed) string {
	if v == nil {
		return ""
	}
	b := opdFollow(v)
	x := b.v
	add := func(msg string) string {
		if layers != nil && msg != "" {
			*layers = append(*layers, opdNamed{Name: msg, Type: opdShortType(x.Type)})
		}
		return msg
	}
	switch {
	case x.Unreadable != "":
		return "(cannot be read)"
	case b.null:
		return "nil"
	case b.absent && x.Kind != dkStruct, b.absent && x.Len > 0:
		return "(not loaded)"
	case depth > 24:
		return "…"
	}
	sub := func(path ...string) string {
		f := opdFieldOf(x, path...)
		if f == nil || opdFollow(f).null {
			return ""
		}
		return opdErrMsg(f, depth+1, layers)
	}
	str := func(path ...string) string { return opdStr(x, path...) }
	many := func(f *dlvVariable) (out []string) {
		if f == nil {
			return nil
		}
		l := opdFollow(f).v
		seen := map[string]bool{}
		for i := range l.Children {
			if m := opdErrMsg(&l.Children[i], depth+1, layers); !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
		return out
	}
	join := func(own, cause string) string {
		if own == "" {
			return cause
		}
		if cause == "" {
			return own
		}
		return own + ": " + cause
	}
	t := opdTypeOf(x)
	if s, ok := opdErrWords[t]; ok && s != "" {
		return add(s)
	}
	switch t {
	case "errors.errorString":
		return add(str("s"))
	case "github.com/pkg/errors.fundamental":
		return add(str("msg"))
	case "github.com/pkg/errors.withStack":
		return sub("error")
	case "github.com/pkg/errors.withMessage":
		own := add(str("msg"))
		return join(own, sub("cause"))
	case "fmt.wrapError":
		// msg is the whole text already; its own part is what the wrapped error does not say.
		all := str("msg")
		at := 0
		if layers != nil {
			at = len(*layers)
			*layers = append(*layers, opdNamed{Name: all, Type: "fmt.wrapError"})
		}
		cause := sub("err")
		if layers != nil && cause != "" {
			(*layers)[at].Name = orDefault(strings.TrimRight(strings.TrimSuffix(all, cause), ": "), all)
		}
		return all
	case "fmt.wrapErrors":
		s := add(str("msg"))
		many(opdFieldOf(x, "errs"))
		return s
	case "errors.joinError":
		return strings.Join(many(opdFieldOf(x, "errs")), "; ")
	case "go.uber.org/multierr.multiError":
		return strings.Join(many(opdFieldOf(x, "errors")), "; ")
	case "k8s.io/apimachinery/pkg/util/errors.aggregate":
		if l := many(x); len(l) == 1 {
			return l[0]
		} else {
			return "[" + strings.Join(l, ", ") + "]"
		}
	case "k8s.io/apimachinery/pkg/api/errors.StatusError", "k8s.io/apimachinery/pkg/api/errors.UnexpectedObjectError":
		return add(orDefault(orDefault(str("ErrStatus", "Message"), str("ErrStatus", "Reason")), "(no message)"))
	case "net.OpError":
		s := str("Op")
		if n := str("Net"); n != "" {
			s += " " + n
		}
		src, dst := opdAddrOf(opdFieldOf(x, "Source")), opdAddrOf(opdFieldOf(x, "Addr"))
		switch {
		case src != "" && dst != "":
			s += " " + src + "->" + dst
		case src+dst != "":
			s += " " + src + dst
		}
		return join(add(s), sub("Err"))
	case "net.DNSError":
		s := "lookup " + str("Name")
		if srv := str("Server"); srv != "" {
			s += " on " + srv
		}
		return add(join(s, str("Err")))
	case "net/url.Error":
		return join(add(str("Op")+" "+strconv.Quote(str("URL"))), sub("Err"))
	case "os.SyscallError":
		return join(add(str("Syscall")), sub("Err"))
	case "io/fs.PathError":
		return join(add(str("Op")+" "+str("Path")), sub("Err"))
	case "os/exec.Error":
		return join(add("exec: "+strconv.Quote(str("Name"))), sub("Err"))
	case "strconv.NumError":
		return join(add("strconv."+str("Func")+": parsing "+strconv.Quote(str("Num"))), sub("Err"))
	case "syscall.Errno":
		return add(opdErrno(x))
	case "github.com/go-sql-driver/mysql.MySQLError":
		s := "Error " + str("Number")
		if st := opdFieldOf(x, "SQLState"); st != nil {
			if b := opdBytesOf(st); len(b) == 5 && b[0] != 0 {
				s += " (" + string(b) + ")"
			}
		}
		return add(s + ": " + str("Message"))
	case "github.com/jackc/pgx/v5/pgconn.PgError":
		return add(str("Severity") + ": " + str("Message") + " (SQLSTATE " + str("Code") + ")")
	case "go.mongodb.org/mongo-driver/mongo.CommandError", "go.mongodb.org/mongo-driver/x/mongo/driver.Error":
		s := str("Message")
		if n := str("Name"); n != "" {
			s = "(" + n + ") " + s
		}
		add(s)
		sub("Wrapped") // already part of the message
		return s
	case "go.mongodb.org/mongo-driver/x/mongo/driver/topology.ConnectionError":
		s := str("message")
		if str("init") == "true" {
			s = join("error occurred during connection handshake", s)
		}
		id := "connection(" + str("ConnectionID") + ")"
		if s != "" {
			id += " " + s
			return join(add(id), sub("Wrapped"))
		}
		add(id)
		return strings.TrimSpace(id + " " + sub("Wrapped"))
	case "go.mongodb.org/mongo-driver/x/mongo/driver/topology.ServerSelectionError":
		return join(add("server selection error"), sub("Wrapped"))
	case "go.mongodb.org/mongo-driver/x/mongo/driver/topology.WaitQueueTimeoutError":
		return join(add("timed out while checking out a connection from connection pool"), sub("Wrapped"))
	case "go.mongodb.org/mongo-driver/mongo.WriteException":
		s := "write exception"
		if l := many(opdFieldOf(x, "WriteErrors")); len(l) > 0 {
			s += ": write errors: [" + strings.Join(l, ", ") + "]"
		}
		if c := sub("WriteConcernError"); c != "" {
			s += ": write concern error: " + c
		}
		return s
	case "go.mongodb.org/mongo-driver/mongo.WriteError", "go.mongodb.org/mongo-driver/mongo.WriteConcernError":
		return add(str("Message"))
	case "sigs.k8s.io/controller-runtime/pkg/reconcile.terminalError":
		return join(add("terminal error"), sub("err"))
	case "sigs.k8s.io/controller-runtime/pkg/controller/controllerutil.AlreadyOwnedError":
		return add("Object is already owned by another " + str("Owner", "Kind") + " controller " + str("Owner", "Name"))
	case "k8s.io/client-go/util/exec.CodeExitError":
		return orDefault(sub("Err"), add("command terminated with exit code "+str("Code")))
	case "k8s.io/apimachinery/pkg/api/meta.NoKindMatchError":
		return add(fmt.Sprintf("no matches for kind %q in group %q", str("GroupKind", "Kind"), str("GroupKind", "Group")))
	case "k8s.io/apimachinery/pkg/util/validation/field.Error":
		return add(strings.TrimSuffix(str("Field")+": "+strings.TrimPrefix(str("Type"), "FieldValue")+": "+str("Detail"), ": "))
	case "crypto/x509.HostnameError":
		return add("x509: certificate is not valid for " + str("Host"))
	case "crypto/tls.CertificateVerificationError":
		return join(add("tls: failed to verify certificate"), sub("Err"))
	}

	// An error type nobody named here: its message, and what it wraps, by the usual names.
	switch {
	case x.Kind == dkString:
		return add(x.Value)
	case x.Kind == dkSlice:
		return strings.Join(many(x), "; ")
	case x.Kind != dkStruct:
		return add(strings.TrimSpace(opdShortType(x.Type) + " " + opdNumber(x)))
	}
	own, cause := "", ""
	for i := range x.Children {
		c := &x.Children[i]
		switch strings.ToLower(c.Name) {
		case "s", "msg", "message", "errmsg", "detail", "reason", "text", "description":
			if s := opdStr(x, c.Name); own == "" && c.Kind == dkString && s != "" {
				own = s
			}
		}
	}
	add(own)
	for i := range x.Children {
		c := &x.Children[i]
		if c.Kind != dkInterface || c.Type != "error" || opdFollow(c).null {
			continue
		}
		cause = opdErrMsg(c, depth+1, layers)
		break
	}
	if own != "" && cause != "" && strings.Contains(own, cause) {
		return own
	}
	if own == "" && cause == "" {
		return add(opdShortType(x.Type))
	}
	return join(own, cause)
}

// opdErrno: Delve names the number after a constant; the words are the system's.
func opdErrno(x *dlvVariable) string {
	n := opdNumber(x)
	if s := map[string]string{"1": "operation not permitted", "2": "no such file or directory", "4": "interrupted system call", "9": "bad file descriptor",
		"11": "resource temporarily unavailable", "13": "permission denied", "17": "file exists", "22": "invalid argument", "28": "no space left on device",
		"32": "broken pipe", "99": "cannot assign requested address", "101": "network is unreachable", "103": "software caused connection abort",
		"104": "connection reset by peer", "110": "connection timed out", "111": "connection refused", "113": "no route to host"}[n]; s != "" {
		return s
	}
	return "errno " + n
}

func opdAddrOf(v *dlvVariable) string {
	if v == nil {
		return ""
	}
	b := opdFollow(v)
	if b.null || b.absent {
		return ""
	}
	return opdAddrText(b.v)
}

// opdAddrText is a network address: a TCPAddr's IP and port, a UnixAddr's path.
func opdAddrText(x *dlvVariable) string {
	if ip := opdFieldOf(x, "IP"); ip != nil {
		s := ""
		if raw := opdBytesOf(opdFollow(ip).v); len(raw) == 4 || len(raw) == 16 {
			s = net.IP(raw).String()
		}
		if strings.Contains(s, ":") {
			s = "[" + s + "]"
		}
		return s + ":" + orDefault(opdStr(x, "Port"), "0")
	}
	return orDefault(opdStr(x, "Name"), opdShortType(x.Type))
}
