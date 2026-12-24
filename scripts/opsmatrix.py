#!/usr/bin/env python3
"""Writes app/opsmatrix.yaml and app/opsdefaults.yaml: what every operator release was tested with, and what
its deploy/cr.yaml sets. Operator Summary judges a capture's configuration by them (app/opslintmatrix.go).

  python3 scripts/opsmatrix.py <folder for the downloads>        needs PyYAML and raw.githubusercontent.com

Add a new release to RELEASES and run it again. Nothing here is written by hand: a release whose sources
cannot be read is left out, and a release that is left out gives no judgement."""
import datetime, json, os, re, sys, urllib.request
import yaml

RAW = "https://raw.githubusercontent.com/"
RELEASES = {
    "pxc": "1.14.0 1.14.1 1.15.0 1.15.1 1.16.0 1.16.1 1.17.0 1.18.0 1.19.0 1.19.1 1.20.0",
    "ps": "0.8.0 0.9.0 0.10.0 0.11.0 0.12.0 1.0.0 1.1.0 1.2.0 1.3.0 1.3.1",
    "psmdb": "1.15.0 1.16.0 1.16.1 1.16.2 1.17.0 1.18.0 1.19.0 1.19.1 1.20.0 1.20.1 1.21.0 1.21.1 1.21.2 1.22.0 1.23.0 1.23.1 1.24.0",
    "pg": "2.4.0 2.4.1 2.5.0 2.5.1 2.6.0 2.7.0 2.8.0 2.8.1 2.8.2 2.9.0 3.0.0 3.1.0 3.1.1",
}
PERCONA = {  # docs repository, release note, operator repository, version service's name, its key for the database
    "pxc": ("k8spxc-docs", "docs/ReleaseNotes/Kubernetes-Operator-for-PXC-RN%s.md", "percona-xtradb-cluster-operator", "pxc-operator", "pxc"),
    "ps": ("k8sps-docs", "docs/ReleaseNotes/Kubernetes-Operator-for-PS-RN%s.md", "percona-server-mysql-operator", "ps-operator", "mysql"),
    "psmdb": ("k8spsmdb-docs", "docs/RN/Kubernetes-Operator-for-PSMONGODB-RN%s.md", "percona-server-mongodb-operator", "psmdb-operator", "mongod"),
    "pg": ("k8spg-docs", "docs/ReleaseNotes/Kubernetes-Operator-for-PostgreSQL-RN%s.md", "percona-postgresql-operator", "pg-operator", "postgresql"),
}
CNPG = ["1.%d" % n for n in range(17, 32)]
PGO = "5.8.5 5.8.6 5.8.7 5.8.8 5.8.9 5.8.10 6.0.0 6.0.1 6.0.2 6.0.3 6.0.4".split()
EVEREST = "1.15.2 1.16.2 1.17.1 1.18.0".split()
OPENSHIFT = ["4.%d" % n for n in range(12, 23)]

cache = sys.argv[1]
today = datetime.date.today().isoformat()


def get(path):
    """A file of a public repository, kept in the folder; None when it is not there."""
    keep = os.path.join(cache, path.replace("/", "_"))
    if not os.path.exists(keep):
        try:
            with urllib.request.urlopen(RAW + path, timeout=60) as r:
                body = r.read()
        except urllib.error.HTTPError as e:
            if e.code != 404:
                raise
            body = b""
        with open(keep, "wb") as f:
            f.write(body)
    with open(keep, encoding="utf-8") as f:
        return f.read() or None


def vkey(v):
    return [int(x) for x in re.findall(r"\d+", v)]


def date_of(text):
    for f in ("%B %d, %Y", "%Y-%m-%d"):
        try:
            return datetime.datetime.strptime(text.strip(), f).date().isoformat()
        except ValueError:
            pass
    return None


PLATFORMS = [("GKE", "GKE"), ("EKS", "EKS"), ("AKS", "AKS"), ("DOKS", "DOKS"), ("RKE2", "RKE2"), ("OpenShift", "OpenShift"), ("inikube", "Minikube")]


def platforms(note):
    out = {}
    for line in note.split("\n"):
        if not re.match(r"\s*[*-] ", line):
            continue
        text = re.sub(r"\]\([^)]*\)", "]", line)
        for word, name in PLATFORMS:
            if word not in text or name in out:
                continue
            if name == "Minikube":
                m = re.search(r"Kubernetes v?(1\.\d+)", text)
                if m:
                    out[name] = [m[1], m[1]]
                break
            text = text.split("RKE2", 1)[-1] if name == "RKE2" else text
            v = re.findall(r"(?<![\d.])([14]\.\d+)(?:\.\d+)?", text)
            if v:
                out[name] = [min(v, key=vkey), max(v, key=vkey)]
            break
    return out


def flat(v, path, out):
    """The leaves of cr.yaml, by path. An item of a list of objects is "[]"; what only shows how it is written
    (storages, schedules, users) is an example and not a default."""
    if path in EXAMPLES:
        return
    if isinstance(v, dict):
        for k, x in v.items():
            flat(x, path + "." + k if path else k, out)
    elif isinstance(v, list) and v and isinstance(v[0], dict):
        if path in ("replsets", "instances"):
            flat({k: x for k, x in v[0].items() if k != "name"}, path + "[]", out)
        elif "ffinity" in path:
            out[path] = v
    elif v is not None:
        out[path] = v


EXAMPLES = {"backup.storages", "backup.schedule", "backup.tasks", "backups.pgbackrest.repos", "backups.pgbackrest.manual", "users",
            "secretsName", "sslSecretName", "sslInternalSecretName", "vaultSecretName", "logCollectorSecretName", "secrets", "pmm.secret", "backup.pitr.storageName"}

out, defaults = [], {}
for op, releases in RELEASES.items():
    docs, note_path, repo, service, key = PERCONA[op]
    branches = ["main"] if op != "pg" else ["main", "3.0", "2.0"]
    dates = {}
    for b in branches:
        v = get("percona/%s/%s/variables.yml" % (docs, b))
        for k, d in re.findall(r"""^\s+v?(\d+_\d+_\d+):\s*["']?(\d{4}-\d\d-\d\d)""", v or "", re.M):  # YAML reads 1_20_0 as a number
            dates[k.replace("_", ".")] = d
    for rel in releases.split():
        note = src = None
        for b in branches:
            src = "percona/%s/%s/%s" % (docs, b, note_path % rel)
            note = get(src)
            if note:
                break
        vs = "Percona-Lab/percona-version-service/main/sources/operator.%s.%s.json" % (rel, service)
        svc = get(vs)
        if not note or not svc:
            print("left out:", op, rel, file=sys.stderr)
            continue
        m = re.search(r"\*\*Date\*\*\s*\n+\s*(.*)", note)
        e = {"operator": op, "release": rel, "date": dates.get(rel) or (date_of(m[1]) if m else None)}
        p = platforms(note)
        k8s = [x for n, r in p.items() if n != "OpenShift" for x in r]
        if k8s:
            e["kubernetes"] = [min(k8s, key=vkey), max(k8s, key=vkey)]
        e["platforms"] = p
        images = json.loads(svc)["versions"][0]["matrix"][key]
        tag = lambda v, i: i["image_path"].rsplit(":", 1)[-1]
        order = sorted(images, key=vkey, reverse=True)
        e["database"] = [tag(v, images[v]) for v in order]
        e["recommended"] = [tag(v, images[v]) for v in order if images[v]["status"] == "recommended"]
        e["source"] = [RAW + src, RAW + vs]
        out.append(e)
        cr = get("percona/%s/v%s/deploy/cr.yaml" % (repo, rel))
        if cr:
            d = {}
            flat(next(x for x in yaml.safe_load_all(cr) if x)["spec"], "", d)
            defaults.setdefault(op, {})[rel] = d

pages = {b: get("cloudnative-pg/cloudnative-pg/%s/docs/src/supported_releases.md" % b) for b in ["release-" + v for v in CNPG] + ["main"]}
for v in CNPG:
    # A supported release has a long row (with what else was tested, and PostgreSQL), an old one a short row. The
    # newest page that has each is what the project says last about it.
    long = short = None
    for b, text in pages.items():
        for line in (text or "").split("\n"):
            if re.match(r"\|\s*%s\.x\s*\|" % re.escape(v), line):
                c = [x.strip() for x in line.strip().strip("|").split("|")]
                if len(c) >= 7:
                    long, short = (b, c), (b, [c[0], c[2], c[3], c[4]])
                elif len(c) == 4:
                    short = (b, c)
    if not short:
        print("left out: cnpg", v, file=sys.stderr)
        continue
    versions = lambda s: re.findall(r"1\.\d+", s)
    e = {"operator": "cnpg", "release": v, "ends": re.sub(r"\s+", " ", short[1][2].replace("~", "about")), "supported": versions(short[1][3])}
    e["kubernetes"] = [min(e["supported"], key=vkey), max(e["supported"], key=vkey)]
    if long:
        e["alsoTested"] = [x for x in versions(long[1][5]) if x not in e["supported"]]
        a = re.findall(r"\d+", long[1][6])
        e["postgres"] = [str(n) for n in range(int(a[0]), int(a[1]) + 1)] if len(a) == 2 and "-" in long[1][6] else a
    e["source"] = [RAW + "cloudnative-pg/cloudnative-pg/%s/docs/src/supported_releases.md" % b for b in dict.fromkeys(x[0] for x in (short, long) if x)]
    out.append(e)

for v in PGO:
    src = "CrunchyData/postgres-operator/v%s/config/manager/manager.yaml" % v
    text = get(src)
    majors = sorted(set(re.findall(r"RELATED_IMAGE_POSTGRES_(\d+)\b", text or "")), key=int)
    if majors:
        out.append({"operator": "pgo", "release": v, "postgres": majors, "source": [RAW + src]})

for v in EVEREST:
    src = "openeverest/docs/v%s/docs/install/supported_operators_k8s.md" % v
    text = get(src)
    if not text:
        continue
    ops = {}
    for line in text.split("\n"):
        m = re.match(r"\* .*\((PXC|PSMDB|PG)\)\]\([^)]*\)\s*(.*)", line)
        if m:
            ops[m[1].lower()] = re.findall(r"\d+\.\d+\.\d+", m[2])
    k = re.search(r"\*\*(1\.\d+)\s*\S\s*(1\.\d+)", text)
    out.append({"operator": "everest", "release": v, "kubernetes": [k[1], k[2]], "operators": ops, "source": [RAW + src]})

shift = {}
for v in OPENSHIFT:
    t = get("openshift/kubernetes/release-%s/openshift-hack/images/hyperkube/Dockerfile.rhel" % v)
    m = re.search(r"kubernetes=(1\.\d+)", t or "")
    if m:
        shift[v] = m[1]

app = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "app")


class Q(str):
    pass


yaml.SafeDumper.add_representer(Q, lambda d, s: d.represent_scalar("tag:yaml.org,2002:str", s, style='"'))


def q(v):
    if isinstance(v, str):
        return Q(v)
    if isinstance(v, list):
        return [q(x) for x in v]
    return {k: q(x) for k, x in v.items()} if isinstance(v, dict) else v


def dump(v):
    return yaml.dump(v, Dumper=yaml.SafeDumper, sort_keys=False, default_flow_style=None, width=4000, allow_unicode=True)


with open(os.path.join(app, "opsmatrix.yaml"), "w") as f:
    f.write("""# What each operator release was tested with: written by scripts/opsmatrix.py, not by hand.
# Every entry names the files it was read from; "read" is the day. A release that is not here gives no judgement.
#   kubernetes   the lowest and the highest version its release note names, over every platform but OpenShift
#   platforms    the same for each platform; OpenShift has its own numbers ("openshift" below says which Kubernetes each one is)
#   database     the tags the release offers (Percona's version service), and of them the recommended ones
#   supported, alsoTested, postgres, ends   CloudNativePG's table of supported releases
#   postgres     Crunchy: the majors the release ships an image for. It names no Kubernetes versions in a file that can be read
#   operators    OpenEverest: the operators it bundles
""")
    f.write('read: "%s"\n' % today)
    f.write("openshift: # read from openshift/kubernetes, openshift-hack/images/hyperkube/Dockerfile.rhel of each release branch\n")
    for k, v in shift.items():
        f.write('  "%s": "%s"\n' % (k, v))
    f.write("releases:\n")
    for e in out:
        f.write("  - operator: %s\n" % e.pop("operator"))
        for k, v in e.items():
            if v is None or v == {} or v == []:
                continue
            if k == "source":
                f.write("    source:\n" + "".join("      - %s\n" % s for s in v))
            else:
                f.write("    %s: %s\n" % (k, json.dumps(v, ensure_ascii=False)))

with open(os.path.join(app, "opsdefaults.yaml"), "w") as f:
    f.write("""# What deploy/cr.yaml of each release sets: written by scripts/opsmatrix.py, not by hand. Read %s from
# https://github.com/percona/<operator>/blob/v<release>/deploy/cr.yaml. Lines that are commented out there are not here: they are
# examples. A release that differs from the one before it lists only what differs ("from" names it, null takes a line away).
""" % today)
    for op, rels in defaults.items():
        f.write("%s:\n  repository: percona/%s\n  releases:\n" % (op, PERCONA[op][2]))
        prev = None
        for rel in sorted(rels, key=vkey):
            d = rels[rel]
            f.write('    "%s":\n' % rel)
            show = d
            if prev:
                f.write('      from: "%s"\n' % prev)
                p = rels[prev]
                show = {k: v for k, v in d.items() if k not in p or p[k] != v}
                show.update({k: None for k in p if k not in d})
            f.write("      set:%s\n" % ("" if show else " {}"))
            for k, v in show.items():
                f.write("        %s: %s\n" % (json.dumps(k), json.dumps(v, ensure_ascii=False)))
            prev = rel
