# _lib/mask.py: secrets are masked by default (spec section 12). A masked value shows that it is
# set and its length, never its content. DBC_RAW=1 turns masking off (the kit's --raw). In a run
# by the app (DBC_SECRETS) a masked value also names a ref the app can reveal (base.dbc_secret_ref).
# requires: base
import re

SECRET_KEY = re.compile(
    r"(?i)(pass(word|wd|phrase)?|pwd|secret|token|credential|auth(?!or)|private|cookie|signature|"
    r"api[_-]?key|access[_-]?key|(^|[_.\-])key($|[_.\-])|keyring|vault|sasl|bearer|conninfo|"
    r"masterauth|requirepass|primaryauth|ssl[_-]?key|tls[_-]?key)")


def dbc_raw():
    return dbc_truthy(dbc_flag("DBC_RAW"))


def masked(value, label=None):
    n = len(value.encode("utf-8")) if isinstance(value, str) else len(value)
    ref = dbc_secret_ref(label, value)
    return "******** (set, %d bytes)" % n if not ref else "******** (set, %d bytes, ref %s)" % (n, ref)


def is_secret_key(key):
    return bool(key) and bool(SECRET_KEY.search(str(key)))


def mask(key, value):
    """VALUE, or '******** (set, N bytes)' when KEY looks like a secret (and the value is not empty)"""
    if value is None or value == "" or dbc_raw(): return value
    return masked(value, key) if is_secret_key(key) else value


def mask_env(entries):
    """['NAME=value', …] → masked copies"""
    out = []
    for e in entries:
        k, sep, v = e.partition("=")
        out.append(k + sep + mask(k, v) if sep else e)
    return out


def mask_argv(argv):
    """mask option values in a command line: --password=x, --password x, --foo-secret=x, -pSECRET
    (mysql style; -p<digits> is left alone: a port elsewhere), URLs with user:password@."""
    if dbc_raw(): return list(argv)
    out = []; nxt = False
    for a in argv:
        if nxt:
            out.append(masked(a, nxt) if a else a); nxt = False; continue
        m = re.match(r"^(--?[A-Za-z0-9_.\-]+)=(.*)$", a, re.S)
        if m and is_secret_key(m.group(1)):
            out.append(m.group(1) + "=" + (masked(m.group(2), m.group(1)) if m.group(2) else "")); continue
        if re.match(r"^--?[A-Za-z0-9_.\-]+$", a) and is_secret_key(a) and not a.lower().endswith(("-file", "_file", "-path", "_path")):
            out.append(a); nxt = a; continue
        m = re.match(r"^-p(.+)$", a)
        if m and not m.group(1).isdigit():
            out.append("-p" + masked(m.group(1), "-p")); continue
        out.append(mask_url(a))
    return out


def mask_url(s):
    """scheme://user:secret@host → scheme://user:******** (set, N bytes)@host"""
    if dbc_raw(): return s
    return re.sub(r"(://[^:/@\s]+:)([^@/\s]+)(@)", lambda m: m.group(1) + masked(m.group(2), "URL password") + m.group(3), s)


_SQL_PATTERNS = [
    re.compile(r"(?i)(IDENTIFIED\s+(?:WITH\s+\S+\s+)?(?:BY|AS)\s+)('(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\")"),
    re.compile(r"(?i)(PASSWORD\s*\(\s*)('(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\")"),
    re.compile(r"(?i)((?:SOURCE|MASTER)_PASSWORD\s*=\s*)('(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\")"),
    re.compile(r"(?i)(SET\s+PASSWORD\s+(?:FOR\s+\S+\s+)?=\s*)('(?:[^'\\]|\\.)*'|\"(?:[^\"\\]|\\.)*\")"),
    re.compile(r"(?i)((?:ALTER|CREATE)\s+(?:ROLE|USER)\s+\S+.*?PASSWORD\s+)('(?:[^'\\]|\\.)*')"),
    re.compile(r"(?i)(\bpassword\s*=\s*)('(?:[^'\\]|\\.)*'|\S+)"),  # conninfo strings
    re.compile(r"(?i)^(\s*(?:AUTH|HELLO\s+\S+\s+AUTH\s+\S+)\s+)(\S+)"),
]


def mask_sql(text):
    """statement text with literals after IDENTIFIED BY, PASSWORD(…), SOURCE_PASSWORD=, SET PASSWORD,
    ALTER/CREATE ROLE|USER … PASSWORD, password= (conninfo), AUTH … masked"""
    if not text or dbc_raw(): return text
    for p in _SQL_PATTERNS:
        text = p.sub(lambda m: m.group(1) + masked(m.group(2).strip("'\""), "statement: " + m.group(1).strip()[:40]), text)
    return text
