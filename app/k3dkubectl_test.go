package main

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
)

// failingEngine answers every kubectl with the same failure.
type failingEngine struct {
	Engine
	res ExecResult
}

func (e failingEngine) Exec(context.Context, string, []string, []string) (ExecResult, error) {
	return e.res, nil
}

func (e failingEngine) ExecInput(context.Context, string, string, []string, []string, []byte) (ExecResult, error) {
	return e.res, nil
}

func TestKubectlFailureHoldsNothingItReadOrSent(t *testing.T) {
	const secret = "sample-leak-77"
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	list := `{"items":[{"kind":"Secret","data":{"root":"` + b64 + `"}}]}`
	app := &App{}
	for name, tc := range map[string]struct {
		args []string // kubectl's; apply is tried with none
		res  ExecResult
		want string // the whole error
	}{
		"a partly failed read": {strings.Fields("-n db get secrets,nothing -o json"), ExecResult{list, "Error from server (NotFound): nothing\n", 1},
			"kubectl -n db get secrets,nothing -o json: Error from server (NotFound): nothing"},
		"a read that says nothing": {strings.Fields("get secrets -o json"), ExecResult{list, "", 1},
			"kubectl get secrets -o json: kubectl ended with code 1 and gave no reason"},
		"kubeconfig": {strings.Fields("config view --raw"), ExecResult{secret, "error: no", 1}, "kubectl config view --raw: error: no"},
		"a new Secret": {[]string{"create", "secret", "generic", "x", "--from-literal=AWS_SECRET_ACCESS_KEY=" + secret, "--from-literal", "b=" + secret},
			ExecResult{"", `error: secrets "x" already exists, not ` + secret, 1},
			`kubectl create secret generic x --from-literal=AWS_SECRET_ACCESS_KEY=… --from-literal=b=…: error: secrets "x" already exists, not …`},
		"a patched Secret": {[]string{"patch", "secret", "x", "--type", "merge", "-p", `{"data":{"root":"` + b64 + `"}}`, "--dry-run=server"},
			ExecResult{"", "Error from server: bad value " + b64 + " or " + secret + ` in "{\"data\":{\"root\":\"` + b64 + `\"}}"`, 1},
			`kubectl patch secret x --type merge -p … --dry-run=server: Error from server: bad value … or … in "…"`},
		"a command in a pod": {[]string{"-n", "db", "exec", "p", "-c", "mongod", "--", "mongosh", "mongodb://u:" + secret + "@h"}, ExecResult{secret, "MongoServerError: no\n", 1},
			"kubectl -n db exec p -c mongod -- …: MongoServerError: no"},
		"a previous log is not a patch": {strings.Fields("logs -p pod-1"), ExecResult{"", "none", 1}, "kubectl logs -p pod-1: none"},
		"a rollout tells how far it is": {strings.Fields("rollout status deployment/x"), ExecResult{"0 of 1 updated\n", "error: timed out\n", 1},
			"kubectl rollout status deployment/x: error: timed out\n0 of 1 updated"},
		"an apply repeats its patch": {nil, ExecResult{"secret/a created\n", "Error from server (Invalid): error when applying patch:\n{\"data\":{\"root\":\"" + b64 + "\"}}\nto:\nResource: \"/v1, Resource=secrets\"\nObject: map[" + secret + "]\nfor: \"STDIN\": error when patching \"STDIN\": field is immutable\n", 1},
			`Error from server (Invalid): error when applying the change to "STDIN": error when patching "STDIN": field is immutable`},
		"an older server quotes the JSON": {nil, ExecResult{"", `Error from server (BadRequest): v1.Secret.StringData: ReadString: expects " or n, but found 1, error found in #10 byte of ...|"root":1}|..., bigger context ...|` + secret, 1},
			`Error from server (BadRequest): v1.Secret.StringData: ReadString: expects " or n, but found 1`},
	} {
		ctx := withEngine(context.Background(), failingEngine{res: tc.res})
		said := map[string]string{}
		if tc.args == nil {
			said["apply"] = strings.TrimPrefix(app.kubectlApply(ctx, "c", "db", nil).Error(), "kubectl apply: ")
			said["server-side"] = strings.TrimPrefix(app.kubectlApplyServerSide(ctx, "c", "", nil).Error(), "kubectl apply --server-side: ")
			said["namespace"] = app.kubectlApplyNS(ctx, "c", "db", "").Error()
			said["custom resource"] = strings.TrimPrefix(app.kubectlApplyCR(ctx, "c", "db", designFrame{}, nil, nil).Error(), "kubectl apply: ")
		} else {
			out, err := app.kubectl(ctx, "c", tc.args...)
			said["kubectl"] = err.Error()
			if kubectlVerb(tc.args) != "exec" && strings.Contains(out, secret) {
				t.Errorf("%s: the output holds the secret: %s", name, out)
			}
			quiet, err := app.kubectlQuiet(ctx, "c", tc.args...)
			if err == nil || err.Error() != quiet || !strings.HasSuffix(tc.want, ": "+quiet) {
				t.Errorf("%s: quiet says %q", name, quiet)
			}
		}
		for who, got := range said {
			if got != tc.want {
				t.Errorf("%s, %s:\n%s\nwant:\n%s", name, who, got, tc.want)
			}
			if strings.Contains(got, secret) || strings.Contains(got, b64) {
				t.Errorf("%s, %s: the secret is in the error", name, who)
			}
		}
	}
}

// The Secrets editor sends the end of the error to the browser.
func TestK3DObjectsFailureKeepsSecretsOut(t *testing.T) {
	app := newTestApp(t)
	user, err := app.store.CreateUser("testuser01")
	if err != nil {
		t.Fatal(err)
	}
	st, err := app.store.CreateStack("s", "2h", nil, []byte(`{"nodes":[{"id":"n1","type":"k3d","label":"k-01","frameId":"f1"}],"frames":[{"id":"f1","type":"k3d","label":"k","k3dOperator":"pxc"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", ContainerID: "c", State: DeployRunning, Config: []byte(`{"role":"server","operator":"pxc","namespace":"db"}`)}); err != nil {
		t.Fatal(err)
	}
	const leak = "c2FtcGxlLWxlYWstNzc="
	for _, path := range []string{"objects?kind=secret", "object?kind=secret&name=c1-secrets"} {
		r := httptest.NewRequest("GET", "/x/"+path, nil)
		r = withPrincipal(r, principal{User: user})
		r.SetPathValue("id", "1")
		r.SetPathValue("fid", "f1")
		r = r.WithContext(withEngine(r.Context(), failingEngine{res: ExecResult{`{"items":[{"data":{"root":"` + leak + `"`, "Error from server: etcd timed out", 1}}))
		w := httptest.NewRecorder()
		if strings.HasPrefix(path, "objects") {
			app.handleK3DObjects(w, r)
		} else {
			app.handleK3DObject(w, r)
		}
		if b := w.Body.String(); w.Code != 502 || !strings.Contains(b, "etcd timed out") || strings.Contains(b, leak) {
			t.Errorf("%s: %d %s", path, w.Code, b)
		}
	}
}
