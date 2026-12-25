package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// hunter2 stands for every password in these tests: it must not be in any output.
const k8sTestPw = "hunter2-Zx9"

func TestK8sMaskText(t *testing.T) {
	for name, in := range map[string]string{
		"my.cnf":             "[mysqld]\npassword = " + k8sTestPw + "\nwsrep_sst_auth=\"sst:" + k8sTestPw + "\"\n",
		"my.cnf with spaces": "  report_password   =   'a b " + k8sTestPw + "'\n",
		"yaml":               "db:\n  user: app\n  password: " + k8sTestPw + "\n",
		"yaml list":          "- password: " + k8sTestPw + "\n",
		"yaml quoted":        "  \"password\": \"" + k8sTestPw + "\"\n",
		"yaml block":         "password: |\n  " + k8sTestPw + "\n  " + k8sTestPw + "\nuser: x\n",
		"yaml flow":          "db: {user: app, password: " + k8sTestPw + ", host: h}\n",
		"yaml list of":       "passwords: [" + k8sTestPw + ", other]\n",
		"yaml env":           "- name: DB_PASSWORD\n  value: " + k8sTestPw + "\n",
		"json":               `{"user":"app","password":"` + k8sTestPw + `","host":"h"}`,
		"json pretty":        "{\n  \"apiToken\" : \"" + k8sTestPw + "\"\n}",
		"json escaped quote": `{"password":"a\"` + k8sTestPw + `","host":"h"}`,
		"json in json":       `{"conf":"{\"password\":\"` + k8sTestPw + `\",\"host\":\"h\"}"}`,
		"json env":           `[{"name":"DB_PASSWORD","value":"` + k8sTestPw + `"}]`,
		"properties":         "spring.datasource.password=" + k8sTestPw + "\nspring.datasource.url=jdbc:x\n",
		"properties colon":   "client.secret: " + k8sTestPw + "\n",
		"url":                "see mongodb://app:" + k8sTestPw + "@h1,h2/db?x=1",
		"url with an @":      "postgres://app:p@" + k8sTestPw + "@h/db",
		"url no user":        "redis://:" + k8sTestPw + "@h:6379",
		"url parameter":      "jdbc:mysql://h/db?user=app&password=" + k8sTestPw + "&ssl=true",
		"jdbc semicolons":    "jdbc:sqlserver://h;user=a;password=" + k8sTestPw + ";x=1",
		"go dsn":             "root:" + k8sTestPw + "@tcp(db:3306)/x",
		"user at host":       "dial operator:" + k8sTestPw + "@odps-mysql-0.odps-mysql.default: refused",
		"conninfo":           "primary_conninfo = 'host=h user=repl password=" + k8sTestPw + " sslmode=prefer'",
		"proxysql":           "mysql_users = ( { username = \"a\" , password = \"" + k8sTestPw + "\" , active = 1 } )\nadmin_credentials=\"admin:" + k8sTestPw + "\"",
		"haproxy":            "  stats auth admin:" + k8sTestPw + "\n  user bob insecure-password " + k8sTestPw,
		"valkey":             "requirepass " + k8sTestPw + "\nmasterauth " + k8sTestPw + "\nuser app on >" + k8sTestPw + " ~* +@all",
		"shell":              "export PGPASSWORD=" + k8sTestPw + "\npsql -h x",
		"shell before":       "MYSQL_PWD='" + k8sTestPw + "' mysql -uroot",
		"sql":                "CREATE USER 'a'@'%' IDENTIFIED WITH caching_sha2_password BY '" + k8sTestPw + "';",
		"sql pg":             "ALTER USER a WITH PASSWORD '" + k8sTestPw + "';",
		"mysql -p":           "mysql -h 127.0.0.1 -uroot -p" + k8sTestPw + " -e 'select 1'",
		"mysql path -p":      "sh -c \"/usr/bin/mysqladmin -uroot -p" + k8sTestPw + " ping\"",
		"mysql continued":    "mysqldump \\\n  -p" + k8sTestPw + " db",
		"mongosh -p":         "mongosh -u admin -p " + k8sTestPw + " --eval 1",
		"--password=":        "mysql --password=" + k8sTestPw,
		"--password ":        "mongodump --username a --password " + k8sTestPw + " --host h",
		"valkey-cli":         "valkey-cli -h h -a " + k8sTestPw + " ping",
		"curl":               "curl -k -u admin:" + k8sTestPw + " https://h/",
		"pt tool":            "pt-table-checksum h=1,u=root,p=" + k8sTestPw + ",P=3306",
		"header":             "Authorization: Basic " + k8sTestPw,
		"bearer":             "curl -H 'Authorization: Bearer abcdefghijklmnop" + k8sTestPw + "' https://h/",
		"pem":                "x\n-----BEGIN RSA PRIVATE KEY-----\n" + k8sTestPw + "\n-----END RSA PRIVATE KEY-----\ny",
		"pem in json":        `{"key":"-----BEGIN PRIVATE KEY-----\n` + k8sTestPw + `\n-----END PRIVATE KEY-----\n"}`,
		"pem cut":            "-----BEGIN EC PRIVATE KEY-----\n" + k8sTestPw,
		"probe event":        "Readiness probe failed: command \"mysql -uroot -p" + k8sTestPw + "\" timed out",
		"event env":          "Error: failed to start: env DB_PASSWORD=" + k8sTestPw + " is invalid",
		"short":              "password=h2-Zx9" + k8sTestPw[7:],
		"xml-ish yaml s3":    "s3:\n  access-key-id: " + k8sTestPw + "\n  secret-access-key: " + k8sTestPw + "\n",
		"numbered":           "PASSWORD_1=" + k8sTestPw + "\npassword2=" + k8sTestPw,
		"cut quoted":         `password="` + k8sTestPw,
		"crlf":               "password=" + k8sTestPw + "\r\nport=1\r\n",
	} {
		out := k8sMaskText(in)
		if strings.Contains(out, "hunter2") || strings.Contains(out, "Zx9") {
			t.Errorf("%s: %q", name, out)
		}
		if again := k8sMaskText(out); again != out {
			t.Errorf("%s masks twice: %q then %q", name, out, again)
		}
		for _, keep := range []string{"\"host\":\"h\"", "user: x", "host: h}", "&ssl=true", "sslmode=prefer", "-e 'select 1'", "--host h", ",P=3306", "port=1", "active = 1", "https://h/", ";x=1", "psql -h x"} {
			if strings.Contains(in, keep) && !strings.Contains(out, keep) {
				t.Errorf("%s lost %q: %q", name, keep, out)
			}
		}
	}
}

func TestK8sMaskLeaves(t *testing.T) {
	for _, in := range []string{
		"[mysqld]\nvalidate_password.policy=LOW\nvalidate_password.length=8\ndefault_password_lifetime=90\npassword_history=3\n",
		"innodb_ft_min_token_size=2\nngram_token_size=2\nforeign_key_checks=1\nkey_buffer_size=16M\n",
		"password_encryption = scram-sha-256\n",
		"default_authentication_plugin=mysql_native_password\n",
		"sha256_password_proxy_users=OFF\ndisconnect_on_expired_password=ON\n",
		"ssl_key=/etc/mysql/ssl/tls.key\nssl_cert=/etc/mysql/ssl/tls.crt\n",
		"passwordSecret: cluster1-secrets\nusersSecretName: internal\nsecretName: x\n",
		"valueFrom:\n  secretKeyRef:\n    name: cluster1-secrets\n    key: root\n",
		"MYSQL_PASSWORD_FILE=/run/secrets/root\nPGPASSFILE=/tmp/pass\nPWD=/data\n",
		"mysql -uroot -p$MYSQL_ROOT_PASSWORD -e 'select 1'",
		"mysql -uroot -p\"${PW}\" -h x",
		"mkdir -p /var/lib/mysql && cp -pr /a /b",
		"mysqld --port 3307 -P 3306",
		"Access denied for user 'root'@'10.0.0.1' (using password: YES)",
		"password authentication failed for user \"app\"",
		"MountVolume.SetUp failed for volume \"tls\" : secret \"cluster1-ssl\" not found",
		"references non-existent secret key: tls.crt",
		"failed to sync secret cache: timed out waiting for the condition",
		"0/3 nodes are available: 1 node(s) were unschedulable, 2 node(s) didn't match pod anti-affinity rules.",
		"http://10.42.0.7:8008/readiness returned 503 at 12:00:00",
		"image: percona/percona-xtradb-cluster:8.0.36@sha256:abcdef",
		"percona-server:8.4.6-6.1@sha256:0123abcd is pulled; system:serviceaccount and ops:oncall-team@example.com are names",
		"primary_key: id\nsort_key: name\n",
		"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
		"Successfully assigned default/pod-x to node-a",
		"user nginx;\nworker_processes 1;",
		"basic authentication is on",
		"token_ttl: 5m\nsession_timeout: 3\nmax_tokens: 100",
	} {
		if out := k8sMaskText(in); out != in {
			t.Errorf("masked too much:\n%q\n%q", in, out)
		}
	}
	for _, k := range []string{"secretName", "usersSecretName", "passwordSecret", "credentialsSecret", "sslInternalSecretName", "secretRef", "automountServiceAccountToken2Name",
		"compass", "passwordKey", "keySize", "topologyKey", "monkey", "author", "PASSWORD_FILE", "tokenExpirationSeconds", "checksum/secret", "last-applied-secret", "path"} {
		if k8sHoldsSecret(k) {
			t.Errorf("%s is not a secret", k)
		}
	}
	for _, k := range []string{"password", "MYSQL_ROOT_PASSWORD", "rootPassword", "PGPASSWORD", "DB_PASS", "clientSecret", "CLIENT_SECRET", "AWS_SECRET_ACCESS_KEY",
		"aws_access_key_id", "apiKey", "authToken", "GITHUB_TOKEN", "passphrase", "MYSQL_PWD", "secret", "private-key", "encryptionKey", "PMM_SERVER_API_KEY"} {
		if !k8sHoldsSecret(k) {
			t.Errorf("%s is a secret", k)
		}
	}
}

func TestK8sMaskObjects(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte(k8sTestPw + k8sTestPw))
	packed := base64.StdEncoding.EncodeToString([]byte(`{"spec":{"containers":[{"env":[{"name":"X_PASSWORD","value":"` + k8sTestPw + `"}]}]}}`))
	applied, _ := json.Marshal(`{"stringData":{"p":"` + k8sTestPw + `"}}`)
	docs := map[string]struct {
		doc  string
		keep []string
	}{
		"Secret": {`{"kind":"Secret","type":"Opaque","metadata":{"name":"s","annotations":{"kubectl.kubernetes.io/last-applied-configuration":` + string(applied) + `}},
			"data":{"root":"` + b64 + `","tls.key":"` + b64 + `"},"stringData":{"x":"` + k8sTestPw + `"}}`, []string{`"root":"***"`, `"type":"Opaque"`}},
		"ConfigMap": {`{"kind":"ConfigMap","metadata":{"name":"c"},"data":{"my.cnf":"[client]\npassword=` + k8sTestPw + `\nport=3306","password":"` + k8sTestPw + `",
			"userlist.txt":"\"a\" \"` + k8sTestPw + `\"","app.json":"{\"db\":{\"password\":\"` + k8sTestPw + `\"}}","my-secret.yaml":"a: 1\npassword: ` + k8sTestPw + `","id_rsa":"` + k8sTestPw + `"},
			"binaryData":{"k":"` + b64 + `"}}`, []string{"port=3306", "a: 1"}},
		"Pod": {`{"kind":"Pod","metadata":{"name":"p","annotations":{"percona.com/last-config-hash":"` + packed + `","app/password":"` + k8sTestPw + `"}},"spec":{"containers":[{"name":"c",
			"command":["mysql","-uroot"],"args":["-p` + k8sTestPw + `","-e","select 1"],
			"env":[{"name":"MYSQL_ROOT_PASSWORD","value":"` + k8sTestPw + `"},{"name":"A","value":"b"},{"name":"P","valueFrom":{"secretKeyRef":{"name":"my-secrets","key":"password"}}}],
			"livenessProbe":{"exec":{"command":["mongosh","-u","a","-p","` + k8sTestPw + `","--quiet"]}},
			"readinessProbe":{"exec":{"command":["sh","-c","mysqladmin -p` + k8sTestPw + ` ping"]}},
			"lifecycle":{"preStop":{"exec":{"command":["x","--api-token","` + k8sTestPw + `","--wait"]}}}}],
			"volumes":[{"name":"v","secret":{"secretName":"cluster1-ssl"}}],"imagePullSecrets":[{"name":"regcred"}]},
			"status":{"containerStatuses":[{"state":{"waiting":{"message":"run mysql -p` + k8sTestPw + `: no"}}}]}}`,
			[]string{`"my-secrets"`, `"key":"password"`, `"cluster1-ssl"`, `"regcred"`, `"value":"b"`, `"select 1"`, `"--quiet"`, `"--wait"`, "ping"}},
		"PerconaXtraDBCluster": {`{"kind":"PerconaXtraDBCluster","apiVersion":"pxc.percona.com/v1","metadata":{"name":"c"},"spec":{"secretsName":"cluster1-secrets","sslSecretName":"cluster1-ssl",
			"rootPassword":"` + k8sTestPw + `","pmm":{"serverUser":"admin","apiKey":"` + k8sTestPw + `"},"pxc":{"configuration":"[mysqld]\nwsrep_sst_auth=u:` + k8sTestPw + `\nmax_connections=250"},
			"users":[{"name":"app","password":{"value":"` + k8sTestPw + `"},"passwordSecretRef":{"name":"app-pw","key":"password"}}],
			"backup":{"storages":{"s3":{"s3":{"credentialsSecret":"s3-creds","bucket":"b"}}}}}}`,
			[]string{"cluster1-secrets", "cluster1-ssl", "max_connections=250", "app-pw", "s3-creds"}},
		"PerconaServerMongoDB": {`{"kind":"PerconaServerMongoDB","metadata":{"name":"m"},"spec":{"secrets":{"users":"mongo-users","encryptionKey":"mongo-key","keyFile":"mongo-kf"},"clientSecret":"` + k8sTestPw + `"}}`,
			[]string{"mongo-users", "mongo-key", "mongo-kf"}},
		"StorageClass": {`{"kind":"StorageClass","metadata":{"name":"s"},"parameters":{"restuserpassword":"` + k8sTestPw + `","type":"gp3","csi.storage.k8s.io/provisioner-secret-name":"csi"}}`,
			[]string{"gp3", `"csi"`}},
	}
	for kind, d := range docs {
		it, err := k8sKeepItem([]byte(d.doc), "v1", kind)
		if err != nil {
			t.Fatal(kind, err)
		}
		s := string(it.Raw)
		for _, leak := range []string{"hunter2", "Zx9", b64, packed} {
			if strings.Contains(s, leak) {
				t.Errorf("%s keeps %s: %s", kind, leak, s)
			}
		}
		for _, k := range d.keep {
			if !strings.Contains(s, k) {
				t.Errorf("%s lost %s: %s", kind, k, s)
			}
		}
	}
	it, _ := k8sKeepItem([]byte(`{"kind":"X","metadata":{"name":"n"},"status":{"lsn":9223372036854775807}}`), "v1", "X")
	if !strings.Contains(string(it.Raw), "9223372036854775807") {
		t.Errorf("a big number lost digits: %s", it.Raw)
	}
}

// Real clusters: what masking changes in them is short enough to read.
func TestK8sMaskFixtures(t *testing.T) {
	for _, name := range []string{"pxc-broken", "psmdb-ready", "cnpg-ready"} {
		m, raw := k8sFixture(t, name)
		seen := map[string]bool{}
		for _, it := range m.Items {
			if it.Kind == "Secret" {
				continue
			}
			kept, err := k8sKeepItem(it.Raw, it.APIVersion, it.Kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"spec", "status", "data"} {
				var a, b map[string]any
				json.Unmarshal(it.Raw, &a)
				json.Unmarshal(kept.Raw, &b)
				if it.Kind == "Node" {
					continue
				}
				for _, c := range k8sPathDiff(k, a[k], b[k], 50) {
					if l := it.Kind + " " + c.Key; !seen[l] {
						seen[l] = true
						t.Logf("%s %s/%s: %.150q -> %.150q", name, it.Kind, it.Metadata.Name, c.From, c.To)
					}
				}
			}
		}
		for _, e := range k8sParseEvents(raw["events.json"]) {
			if out := k8sMaskText(e.Message); out != e.Message {
				t.Errorf("an event of %s: %q -> %q", name, e.Message, out)
			}
		}
	}
}

// A volume that is named after its Secret: what the kubelet says about it is no value.
func TestK8sMaskSecretNotFound(t *testing.T) {
	for _, s := range []string{
		`MountVolume.SetUp failed for volume "db-encryption-key" : secret "db-encryption-key" not found`,
		"  note: 'MountVolume.SetUp failed for volume \"db-encryption-key\" : secret",
		"  encryptionKey: a1-mongodb-encryption-key",
		`{"message":"MountVolume.SetUp failed for volume \"db-encryption-key\" : secret \"db-encryption-key\" not found"}`,
	} {
		if got := k8sMaskText(s); got != s {
			t.Errorf("%s\nbecame %s", s, got)
		}
	}
	if got := k8sMaskText(`encryption-key : secret "hunter2" is it`); strings.Contains(got, "key : secret ") {
		t.Errorf("a value got through: %s", got)
	}
}
