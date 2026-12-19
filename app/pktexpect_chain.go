package main

// pktexpect_chain.go — answering recipe expectations from the exchanges model
// (pktexchange.go) rather than from rows of packets.
//
// The model knows what the packet checker has to guess: a login is one auth exchange
// with the dependency's exchanges under it, even over TLS where its end is inferred; an
// LDAP bind and its answer are one exchange with the DN and the result. Elections,
// failovers, commits, routed and redirected commands and syncs are derived chains
// (pktexpect_cluster.go). Lines the model cannot answer fall through to the packet checker.

import (
	"fmt"
	"strings"
)

type pktChainChecker struct{}

func init() {
	pktExpectCheckers = append([]pktExpectChecker{pktChainChecker{}}, pktExpectCheckers...)
}

func (pktChainChecker) Name() string { return "chains" }

func (env *pktExpectEnv) exchangesModel() *pktModel {
	if env.model == nil && env.Decoded != nil {
		in := pktModelIn{D: env.Decoded}
		if env.Capture != nil {
			in = pktModelInput(env.Capture, env.Decoded)
			in.D = env.Decoded
		}
		env.model = pktBuildModel(in)
	}
	return env.model
}

// inAction says whether an exchange overlaps the action's run, when there was one.
func (env *pktExpectEnv) inAction(x *pktExchange) bool {
	a := env.Action
	if a == nil || a.StartedAt == 0 {
		return true
	}
	end := a.EndedAt
	if end == 0 {
		end = a.StartedAt + 3600
	}
	return x.End >= a.StartedAt-0.5 && x.Start <= end+0.5
}

func (pktChainChecker) Check(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	switch {
	case e.Chain == "login" && e.RoundTrips == nil && (e.Outcome != "" || e.DurationMs != nil):
		return pktCheckLoginByModel(env, e)
	case pktDerivedKinds[e.Chain] != "":
		return pktCheckDerivedChain(env, e)
	case e.Chain == "statement":
		return pktCheckStatementByModel(env, e)
	case len(e.Exchange) > 0 && e.Count == nil && e.Seen == nil:
		return pktCheckExchangeByModel(env, e)
	}
	return pktExpectResult{}, false
}

// pktCheckLoginByModel reads the last login (auth exchange) to a server-role address.
func pktCheckLoginByModel(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	m := env.exchangesModel()
	if m == nil {
		return pktExpectResult{}, false
	}
	servers := env.Roles["server"]
	var login *pktExchange
	for _, x := range m.Exchanges {
		if x.Kind != "auth" || !env.inAction(x) {
			continue
		}
		if len(servers) > 0 && !pktIn(pktIPOf(x.Server), servers) {
			continue
		}
		login = x
	}
	if login == nil {
		return pktExpectResult{}, false // let the packet checker say what it can
	}
	seen := fmt.Sprintf("%s %s in %s ms", login.Label, login.Outcome, pktExpectNum(roundMS(login.DurMS)))
	if login.ErrCode != "" {
		seen += " (" + login.ErrCode + ")"
	}
	if login.Note != "" {
		seen += "; " + login.Note
	}
	if e.DurationMs != nil {
		return pktExpectResult{State: pktPassFail(e.DurationMs.holds(login.DurMS)), Seen: seen}, true
	}
	switch e.Outcome {
	case "any":
		return pktExpectResult{State: "pass", Seen: seen}, true
	case "ok":
		return pktExpectResult{State: pktPassFail(login.Outcome == "ok"), Seen: seen}, true
	case "error":
		return pktExpectResult{State: pktPassFail(login.Outcome == "error"), Seen: seen}, true
	}
	return pktExpectResult{}, false
}

// pktCheckExchangeByModel matches exchanges by protocol, operation (in the label or the
// command) and the other fields as globs against the DN, name, user and label.
func pktCheckExchangeByModel(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	m := env.exchangesModel()
	if m == nil {
		return pktExpectResult{}, false
	}
	proto := strings.ToLower(e.Exchange["proto"])
	op := strings.ToLower(e.Exchange["op"])
	var matched []*pktExchange
	anyProto := false
	for _, x := range m.Exchanges {
		if proto != "" && strings.ToLower(x.Proto) != proto {
			continue
		}
		anyProto = true
		if !env.inAction(x) {
			continue
		}
		hay := strings.ToLower(strings.Join([]string{x.Label, x.Command, x.DN, x.Name, x.User}, " "))
		if op != "" && !strings.Contains(hay, op) {
			continue
		}
		ok := true
		for k, v := range e.Exchange {
			if k == "proto" || k == "op" {
				continue
			}
			if !pktGlobIn(strings.ToLower(v), hay) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, x)
		}
	}
	if !anyProto {
		return pktExpectResult{}, false
	}
	if len(matched) == 0 {
		return pktExpectResult{State: "fail", Seen: "no matching exchange"}, true
	}
	describe := func(x *pktExchange) string {
		s := x.Label + " " + x.Outcome
		if x.ErrCode != "" {
			s += " " + x.ErrCode
		}
		return s
	}
	if e.Result == nil && e.Outcome == "" {
		return pktExpectResult{State: "pass", Seen: fmt.Sprintf("%d matching exchanges, first: %s", len(matched), describe(matched[0]))}, true
	}
	for _, x := range matched {
		code := x.ErrCode
		if code == "" && x.Outcome == "ok" {
			code = "0"
		}
		if e.Result != nil && code == string(*e.Result) {
			return pktExpectResult{State: "pass", Seen: "result " + code + ": " + describe(x)}, true
		}
		if e.Result == nil && (e.Outcome == "any" || (e.Outcome == "ok") == (x.Outcome == "ok")) {
			return pktExpectResult{State: "pass", Seen: describe(x)}, true
		}
	}
	return pktExpectResult{State: "fail", Seen: "matching exchanges, none with that result: " + describe(matched[len(matched)-1])}, true
}

func roundMS(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }
