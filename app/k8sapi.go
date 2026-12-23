package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// k8sapi.go: a small client for a cluster's own API server.
//
// The watcher holds some twenty streams open per cluster. As kubectl processes on the node that
// is twenty times forty megabytes; as streams of one HTTP/2 connection it is nothing the node
// notices. The connection goes through the stack's own dialer (nodedial.go), so it works where
// the node's address is not routable, and through a plain one for a cluster added by kubeconfig.

type k8sAPI struct {
	base   string
	hc     *http.Client
	bearer string

	crds         string // the definitions as last read: names and versions
	known, other []k8sResource

	mu     sync.Mutex
	asked  time.Time
	answer error
}

// k8sAPIError is an answer from the API server that is not a success.
type k8sAPIError struct {
	Code    int
	Message string
}

func (e *k8sAPIError) Error() string { return e.Message }

// k8sAPICode is the HTTP status of an API server's refusal, or 0.
func k8sAPICode(err error) int {
	var e *k8sAPIError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

type k8sKubeconfigDoc struct {
	CurrentContext string `json:"current-context"`
	Contexts       []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster   string `json:"cluster"`
			User      string `json:"user"`
			Namespace string `json:"namespace"`
		} `json:"context"`
	} `json:"contexts"`
	Clusters []struct {
		Name    string `json:"name"`
		Cluster struct {
			Server        string `json:"server"`
			CAData        string `json:"certificate-authority-data"`
			CAFile        string `json:"certificate-authority"`
			Insecure      bool   `json:"insecure-skip-tls-verify"`
			TLSServerName string `json:"tls-server-name"`
			ProxyURL      string `json:"proxy-url"`
		} `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string `json:"name"`
		User struct {
			CertData string          `json:"client-certificate-data"`
			KeyData  string          `json:"client-key-data"`
			CertFile string          `json:"client-certificate"`
			KeyFile  string          `json:"client-key"`
			Token    string          `json:"token"`
			TokFile  string          `json:"tokenFile"`
			Username string          `json:"username"`
			Exec     json.RawMessage `json:"exec"`
			Provider json.RawMessage `json:"auth-provider"`
		} `json:"user"`
	} `json:"users"`
}

var k8sPingAfter, k8sPingWait = 10 * time.Second, 10 * time.Second

// newK8sAPI builds a client from a kubeconfig's current context. server replaces its address when
// not empty (a node's own kubeconfig points at its loopback), serverName the name its certificate
// is checked for, and dial how it is reached.
func newK8sAPI(kubeconfig []byte, server, serverName string, dial dialFunc) (*k8sAPI, error) {
	var doc k8sKubeconfigDoc
	if err := yaml.Unmarshal(kubeconfig, &doc); err != nil {
		return nil, errors.New("this is not a kubeconfig")
	}
	if len(doc.Clusters) == 0 || len(doc.Users) == 0 {
		return nil, errors.New("this kubeconfig names no cluster or no user")
	}
	cl, us := doc.Clusters[0], doc.Users[0]
	for _, c := range doc.Contexts {
		if c.Name != doc.CurrentContext {
			continue
		}
		for _, x := range doc.Clusters {
			if x.Name == c.Context.Cluster {
				cl = x
			}
		}
		for _, x := range doc.Users {
			if x.Name == c.Context.User {
				us = x
			}
		}
	}
	set := func(r json.RawMessage) bool { return len(r) > 0 && string(r) != "null" }
	if set(us.User.Exec) || set(us.User.Provider) {
		return nil, errors.New("this kubeconfig signs in by running a program, which DBCanvas does not do. Use one with a token or a client certificate")
	}
	if us.User.TokFile != "" && us.User.Token == "" {
		return nil, errors.New("this kubeconfig points at a token file. Put the token itself in it, as token:")
	}
	if cl.Cluster.ProxyURL != "" {
		return nil, errors.New("this kubeconfig goes through a proxy (proxy-url), which DBCanvas does not do")
	}
	if us.User.Username != "" && us.User.Token == "" && us.User.CertData == "" {
		return nil, errors.New("this kubeconfig signs in with a user name and a password, which Kubernetes no longer takes. Use one with a token or a client certificate")
	}
	if (cl.Cluster.CAFile != "" && cl.Cluster.CAData == "") || (us.User.CertFile != "" && us.User.CertData == "") || (us.User.KeyFile != "" && us.User.KeyData == "") {
		return nil, errors.New("this kubeconfig points at certificate files. Export one with them inside: kubectl config view --raw --flatten --minify")
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: cl.Cluster.Insecure, ServerName: orDefault(serverName, cl.Cluster.TLSServerName)}
	if cl.Cluster.CAData != "" && !cl.Cluster.Insecure {
		pem, err := base64.StdEncoding.DecodeString(cl.Cluster.CAData)
		if err != nil {
			return nil, errors.New("the kubeconfig's certificate authority cannot be read")
		}
		tc.RootCAs = x509.NewCertPool()
		if !tc.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("the kubeconfig's certificate authority cannot be read")
		}
	}
	if us.User.CertData != "" {
		crt, err1 := base64.StdEncoding.DecodeString(us.User.CertData)
		key, err2 := base64.StdEncoding.DecodeString(us.User.KeyData)
		pair, err3 := tls.X509KeyPair(crt, key)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, errors.New("the kubeconfig's client certificate cannot be read")
		}
		tc.Certificates = []tls.Certificate{pair}
	}
	base := strings.TrimRight(orDefault(server, cl.Cluster.Server), "/")
	if u, err := url.Parse(base); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("the kubeconfig's server address is not a URL")
	}
	tr := &http.Transport{TLSClientConfig: tc, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 5 * time.Minute,
		// A node that was paused or cut off never closes its streams: ask whether it is there.
		HTTP2: &http.HTTP2Config{SendPingTimeout: k8sPingAfter, PingTimeout: k8sPingWait}}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	tr.DialContext = dial
	return &k8sAPI{base: base, hc: &http.Client{Transport: tr}, bearer: us.User.Token}, nil
}

// stream opens a GET whose body is read as it comes: a watch, a followed log.
func (c *k8sAPI) stream(ctx context.Context, path string) (io.ReadCloser, error) {
	return c.open(ctx, path, "application/json, */*")
}

func (c *k8sAPI) open(ctx context.Context, path, accept string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var st struct {
			Message string `json:"message"`
		}
		json.Unmarshal(b, &st)
		return nil, &k8sAPIError{resp.StatusCode, orDefault(st.Message, orDefault(strings.TrimSpace(string(b)), resp.Status))}
	}
	return resp.Body, nil
}

// k8sAPIMax is the most one answer may hold.
const k8sAPIMax = 128 << 20

func (c *k8sAPI) get(ctx context.Context, path string) ([]byte, error) {
	return c.read(ctx, path, "application/json, */*")
}

func (c *k8sAPI) read(ctx context.Context, path, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	body, err := c.open(ctx, path, accept)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, k8sAPIMax+1))
	if err == nil && len(b) > k8sAPIMax {
		err = &k8sAPIError{http.StatusRequestEntityTooLarge, fmt.Sprintf("the API server's answer to %s is over %d MB", path, k8sAPIMax>>20)}
	}
	return b, err
}

// again asks a server that broke off whether it is back. Twenty streams break at once: one asks
// and opens the new connection, the others get its answer.
func (c *k8sAPI) again(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.asked) > k8sRetryStep {
		c.answer = k8sAlive(ctx, c)
		c.asked = time.Now()
	}
	return c.answer
}

func (c *k8sAPI) close() { c.hc.CloseIdleConnections() }

// ---------------------------------------------------------------- what to watch

// k8sResource is one resource type of the API server.
type k8sResource struct {
	Group   string `json:"group"`
	Version string `json:"version"`
	Plural  string `json:"plural"`
	Kind    string `json:"kind"`
}

// key names a resource the way kubectl does: "certificates.cert-manager.io".
func (r k8sResource) key() string { return r.Plural + "." + r.Group }

func (r k8sResource) apiVersion() string {
	if r.Group == "" {
		return r.Version
	}
	return r.Group + "/" + r.Version
}

func (r k8sResource) path() string {
	if r.Group == "" {
		return "/api/" + r.Version + "/" + r.Plural
	}
	return "/apis/" + r.Group + "/" + r.Version + "/" + r.Plural
}

// k8sWatched are the built-in kinds every cluster is watched for. A cluster that does not serve
// one goes without it.
var k8sWatched = []k8sResource{
	{"", "v1", "nodes", "Node"}, {"", "v1", "pods", "Pod"},
	{"apps", "v1", "statefulsets", "StatefulSet"}, {"apps", "v1", "deployments", "Deployment"},
	{"apps", "v1", "replicasets", "ReplicaSet"}, {"apps", "v1", "daemonsets", "DaemonSet"},
	{"batch", "v1", "jobs", "Job"}, {"batch", "v1", "cronjobs", "CronJob"},
	{"", "v1", "persistentvolumeclaims", "PersistentVolumeClaim"}, {"", "v1", "persistentvolumes", "PersistentVolume"},
	{"", "v1", "services", "Service"}, {"policy", "v1", "poddisruptionbudgets", "PodDisruptionBudget"},
	{"", "v1", "configmaps", "ConfigMap"}, {"", "v1", "secrets", "Secret"},
	{"storage.k8s.io", "v1", "storageclasses", "StorageClass"},
	{"discovery.k8s.io", "v1", "endpointslices", "EndpointSlice"},
	{"networking.k8s.io", "v1", "ingresses", "Ingress"}, {"networking.k8s.io", "v1", "networkpolicies", "NetworkPolicy"},
	{"autoscaling", "v2", "horizontalpodautoscalers", "HorizontalPodAutoscaler"},
	{"coordination.k8s.io", "v1", "leases", "Lease"},
	{"", "v1", "events", "Event"},
}

// k8sKnownGroup says whether an API group's custom resources are watched without being asked for:
// the operators DBCanvas installs, cert-manager and volume snapshots.
func k8sKnownGroup(g string) bool {
	return len(k8sManagedGroups[g]) > 0 || g == "snapshot.storage.k8s.io" ||
		strings.HasSuffix(g, ".percona.com") || strings.HasSuffix(g, ".cnpg.io") || strings.HasSuffix(g, ".crunchydata.com")
}

// discover lists the custom resources the cluster serves: the ones of known groups, and the rest
// by name for the page to offer.
//
// The definitions of the operators are tens of megabytes of schema, and this is asked twice a
// minute: their names and versions alone say whether to read them again. One caller at a time.
func (c *k8sAPI) discover(ctx context.Context) (known, other []k8sResource, err error) {
	const path = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"
	b, err := c.read(ctx, path, "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1, application/json")
	if k8sAPICode(err) == http.StatusForbidden {
		return c.discoverServed(ctx)
	}
	if err != nil {
		return nil, nil, err
	}
	var names struct {
		Items []struct {
			Metadata struct {
				Name            string `json:"name"`
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &names); err != nil {
		return nil, nil, err
	}
	is := "crds"
	for _, it := range names.Items {
		is += " " + it.Metadata.Name + "@" + it.Metadata.ResourceVersion
	}
	if is == c.crds {
		return slices.Clone(c.known), slices.Clone(c.other), nil
	}
	if b, err = c.get(ctx, path); err != nil {
		return nil, nil, err
	}
	if known, other, err = k8sReadCRDs(b); err != nil {
		return nil, nil, err
	}
	c.crds, c.known, c.other = is, slices.Clone(known), slices.Clone(other)
	return known, other, nil
}

// discoverServed is discover for an access that may not list the definitions: everybody signed in
// may ask what is served.
func (c *k8sAPI) discoverServed(ctx context.Context) (known, other []k8sResource, err error) {
	b, err := c.get(ctx, "/apis")
	if err != nil {
		return nil, nil, err
	}
	var groups struct {
		Groups []struct {
			Name      string `json:"name"`
			Preferred struct {
				Version string `json:"version"`
			} `json:"preferredVersion"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(b, &groups); err != nil {
		return nil, nil, err
	}
	for _, g := range groups.Groups {
		if k8sBuiltinGroup(g.Name) || g.Name == "metrics.k8s.io" || g.Preferred.Version == "" {
			continue
		}
		b, err := c.get(ctx, "/apis/"+g.Name+"/"+g.Preferred.Version)
		if err != nil {
			if k8sAPICode(err) == 0 {
				return nil, nil, err
			}
			continue
		}
		var list struct {
			Resources []struct {
				Name, Kind string
				Verbs      []string
			} `json:"resources"`
		}
		json.Unmarshal(b, &list)
		for _, x := range list.Resources {
			if strings.Contains(x.Name, "/") || !containsStr(x.Verbs, "list") || !containsStr(x.Verbs, "watch") {
				continue
			}
			r := k8sResource{Group: g.Name, Version: g.Preferred.Version, Plural: x.Name, Kind: x.Kind}
			if k8sKnownGroup(r.Group) {
				known = append(known, r)
			} else {
				other = append(other, r)
			}
		}
	}
	return known, other, nil
}

// k8sReadCRDs reads a list of CustomResourceDefinitions.
func k8sReadCRDs(b []byte) (known, other []k8sResource, err error) {
	var list struct {
		Items []struct {
			Spec struct {
				Group string `json:"group"`
				Names struct {
					Plural string `json:"plural"`
					Kind   string `json:"kind"`
				} `json:"names"`
				Versions []struct {
					Name       string `json:"name"`
					Served     bool   `json:"served"`
					Storage    bool   `json:"storage"`
					Deprecated bool   `json:"deprecated"`
				} `json:"versions"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, nil, err
	}
	for _, it := range list.Items {
		v := ""
		for _, x := range it.Spec.Versions {
			if x.Served && (v == "" || x.Storage) {
				v = x.Name
			}
		}
		if v == "" {
			continue
		}
		r := k8sResource{Group: it.Spec.Group, Version: v, Plural: it.Spec.Names.Plural, Kind: it.Spec.Names.Kind}
		if k8sKnownGroup(r.Group) {
			known = append(known, r)
		} else {
			other = append(other, r)
		}
	}
	return known, other, nil
}
