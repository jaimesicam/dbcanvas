package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ------------------------------------------------------------- generator ids

// Generator IDs (the combobox options). "auto" is resolved to a concrete one when the job is
// set up; "skip"/"default" control whether the column is inserted at all.
const (
	genAuto      = "auto"
	genSkip      = "skip"
	genDefault   = "default"
	genNull      = "null"
	genSeqInt    = "seqint"
	genRandInt   = "randint"
	genRandBig   = "randbigint"
	genDecimal   = "decimal"
	genBool      = "bool"
	genUuid      = "uuid"
	genFirstName = "firstname"
	genLastName  = "lastname"
	genFullName  = "fullname"
	genUsername  = "username"
	genEmail     = "email"
	genPhone     = "phone"
	genAddress   = "address"
	genCity      = "city"
	genCountry   = "country"
	genCompany   = "company"
	genJobTitle  = "jobtitle"
	genURL       = "url"
	genIP        = "ipaddr"
	genMAC       = "macaddr"
	genDate      = "date"
	genTimestamp = "timestamp"
	genTSTime    = "ts_timestamp"
	genJSONObj   = "json_object"
	genText      = "text"
	genLorem     = "lorem"
	genConstant  = "constant"
	genEnum      = "enum"
	genFK        = "fk"
	genVector    = "pgvector" // the id saved plans use; it fills MySQL's VECTOR too
	genTSMetric  = "ts_metric"
	genTSDevice  = "ts_device"

	// Added with the type coverage and the realistic-data generators.
	genYear        = "year"
	genTimeOfDay   = "timeofday"
	genInterval    = "interval"
	genBytes       = "bytes"
	genUUIDBin     = "uuid_bin"
	genBits        = "bits"
	genSet         = "set"
	genGeoPoint    = "geo_point"
	genRange       = "range"
	genArrayOf     = "array_of"
	genXML         = "xml"
	genIPv6        = "ipv6"
	genStreet      = "street"
	genRegion      = "region"
	genPostcode    = "postcode"
	genCountryCode = "country_code"
	genLat         = "lat"
	genLon         = "lon"
	genGender      = "gender"
	genAge         = "age"
	genDOB         = "dob"
	genRecent      = "recent"
	genAfter       = "after"
	genPrice       = "price"
	genPct         = "pct"
	genNormal      = "normal"
	genSentence    = "sentence"
	genParagraph   = "paragraph"
	genTitle       = "title"
	genPattern     = "pattern"
	genOneOf       = "oneof"
	genWeighted    = "weighted"
	genSKU         = "sku"
	genCurrency    = "currency"
	genEAN13       = "ean13"
	genISBN        = "isbn"
	genToken       = "token"
	genHexHash     = "hexhash"
	genPwHash      = "pwhash"
	genHostname    = "hostname"
	genUserAgent   = "useragent"
	genHTTPMethod  = "http_method"
	genHTTPStatus  = "http_status"
	genMime        = "mime"
	genSlug        = "slug"
	genColor       = "color"
	genProduct     = "product"
	genCategory    = "category"
	genULID        = "ulid"
	genUUID7       = "uuid7"
	genSelfTree    = "self_tree"
	// Computed from the row's other columns (F5): an expression in the scenario language,
	// or another column's value as it is.
	genExpr = "expr"
	genCopy = "copy"
)

// knownSQLGens is every generator id the SQL engines accept, for validation.
var knownSQLGens = map[string]bool{}

func init() {
	for _, g := range []string{genAuto, genSkip, genDefault, genNull, genSeqInt, genRandInt, genRandBig, genDecimal, genBool,
		genUuid, genFirstName, genLastName, genFullName, genUsername, genEmail, genPhone, genAddress, genCity, genCountry,
		genCompany, genJobTitle, genURL, genIP, genMAC, genDate, genTimestamp, genTSTime, genJSONObj, genText, genLorem,
		genConstant, genEnum, genFK, genVector, genTSMetric, genTSDevice, genYear, genTimeOfDay, genInterval, genBytes,
		genUUIDBin, genBits, genSet, genGeoPoint, genRange, genArrayOf, genXML, genIPv6, genStreet, genRegion, genPostcode,
		genCountryCode, genLat, genLon, genGender, genAge, genDOB, genRecent, genAfter, genPrice, genPct, genNormal,
		genSentence, genParagraph, genTitle, genPattern, genOneOf, genWeighted, genSKU, genCurrency, genEAN13, genISBN,
		genToken, genHexHash, genPwHash, genHostname, genUserAgent, genHTTPMethod, genHTTPStatus, genMime, genSlug,
		genColor, genProduct, genCategory, genULID, genUUID7, genSelfTree, genExpr, genCopy} {
		knownSQLGens[g] = true
	}
}

// ------------------------------------------------------------- type kinds

// Type kinds. The kind decides which generators a column is offered and which one it gets by
// default; a name rule only ever chooses among generators of the column's own kind.
const (
	kInt         = "int"
	kFloat       = "float"
	kBool        = "bool"
	kDate        = "date"
	kTime        = "time"
	kTimestamp   = "timestamp"
	kYear        = "year"
	kInterval    = "interval"
	kUUID        = "uuid"
	kJSON        = "json"
	kNet         = "net"
	kMAC         = "mac"
	kText        = "text"
	kBinary      = "binary"
	kBits        = "bits"
	kGeo         = "geo"
	kRange       = "range"
	kArray       = "array"
	kVector      = "vector"
	kXML         = "xml"
	kTSVector    = "tsvector"
	kUnsupported = "unsupported"
)

// typeKind buckets a type name (PostgreSQL typname or MySQL data_type) into a kind.
func typeKind(udt string) string {
	u := strings.ToLower(udt)
	if strings.HasPrefix(u, "_") {
		return kArray
	}
	switch u {
	case "int2", "int4", "int8", "smallint", "integer", "bigint", "tinyint", "mediumint", "int", "oid":
		return kInt
	case "numeric", "decimal", "float4", "float8", "real", "money", "float", "double", "double precision", "dec", "fixed":
		return kFloat
	case "bool", "boolean":
		return kBool
	case "date":
		return kDate
	case "time", "timetz":
		return kTime
	case "timestamp", "timestamptz", "datetime":
		return kTimestamp
	case "year":
		return kYear
	case "interval":
		return kInterval
	case "uuid":
		return kUUID
	case "json", "jsonb":
		return kJSON
	case "inet", "cidr":
		return kNet
	case "macaddr", "macaddr8":
		return kMAC
	case "char", "varchar", "bpchar", "text", "name", "citext", "tinytext", "mediumtext", "longtext",
		"character", "character varying", "enum":
		return kText
	case "bytea", "binary", "varbinary", "blob", "tinyblob", "mediumblob", "longblob":
		return kBinary
	case "bit", "varbit":
		return kBits
	case "point", "geometry", "linestring", "polygon", "multipoint", "geography":
		return kGeo
	case "int4range", "int8range", "numrange", "tsrange", "tstzrange", "daterange":
		return kRange
	case "vector", "halfvec", "sparsevec":
		return kVector
	case "xml":
		return kXML
	case "tsvector":
		return kTSVector
	case "set":
		return kText
	}
	return kUnsupported
}

// colKind is a column's kind, with the MySQL boolean idiom.
func colKind(c dgColumn) string {
	if c.DataType == "tinyint(1)" {
		return kBool
	}
	if c.VectorDim > 0 {
		return kVector
	}
	return typeKind(c.UDT)
}

// isTextLong is true for a text column with room for prose.
func isTextLong(c dgColumn) bool {
	switch strings.ToLower(c.UDT) {
	case "text", "mediumtext", "longtext", "citext":
		return true
	}
	return c.CharLen == 0 || c.CharLen >= 200
}

// hasDBDefault is true when leaving the column out of the INSERT is valid.
func hasDBDefault(c dgColumn) bool {
	return c.IsGenerated || c.IsIdentity || c.Default != "" || c.Nullable
}

// intMax returns a type-safe default upper bound for a random integer.
func intMax(c dgColumn) float64 {
	unsigned := strings.Contains(strings.ToLower(c.DataType), "unsigned")
	switch strings.ToLower(strings.TrimPrefix(c.UDT, "_")) {
	case "bit":
		return 1
	case "int1", "tinyint":
		if unsigned {
			return 255
		}
		return 127
	case "int2", "smallint":
		if unsigned {
			return 65535
		}
		return 32767
	case "mediumint":
		if unsigned {
			return 16777215
		}
		return 8388607
	case "int8", "bigint":
		return 1_000_000_000
	default:
		return 1_000_000
	}
}

// intRange is the type's full range, for validating min and max.
func intRange(c dgColumn) (float64, float64) {
	unsigned := strings.Contains(strings.ToLower(c.DataType), "unsigned")
	var bits float64
	switch strings.ToLower(c.UDT) {
	case "tinyint":
		bits = 8
	case "int2", "smallint":
		bits = 16
	case "mediumint":
		bits = 24
	case "int8", "bigint":
		bits = 64
	default:
		bits = 32
	}
	if unsigned {
		return 0, math.Pow(2, bits) - 1
	}
	return -math.Pow(2, bits-1), math.Pow(2, bits-1) - 1
}

// decMax returns the largest value a decimal column holds (capped at 1,000,000 for a
// default range). DECIMAL(3,3) holds 0.999.
func decMax(c dgColumn) float64 {
	if c.NumPrecision > 0 {
		intDigits := c.NumPrecision - c.NumScale
		if intDigits <= 0 {
			return 1 - math.Pow(10, -float64(c.NumScale))
		}
		m := math.Pow(10, float64(intDigits)) - math.Pow(10, -float64(max(c.NumScale, 0)))
		if m > 1_000_000 {
			return 1_000_000
		}
		return m
	}
	return 10000
}

// decCap is the column's true maximum (no default cap), for validation.
func decCap(c dgColumn) float64 {
	if c.NumPrecision > 0 {
		return math.Pow(10, float64(c.NumPrecision-c.NumScale)) - math.Pow(10, -float64(c.NumScale))
	}
	return math.MaxFloat64
}

// ------------------------------------------------------------- name rules

var reFirst = mustRe(`(?i)(^|_)(first_?name|fname|given_?name|forename)($|_)`)
var reLast = mustRe(`(?i)(^|_)(last_?name|lname|surname|family_?name)($|_)`)
var reName = mustRe(`(?i)(^|_)(full_?name|name|display_?name|customer_?name|contact_?name|recipient)($|_)`)
var reEmail = mustRe(`(?i)e[-_]?mail`)
var reUser = mustRe(`(?i)(^|_)(user_?name|login|handle|nick_?name)($|_)`)
var rePhone = mustRe(`(?i)((^|_)(phone|mobile|telephone|tel|fax)|contact_?number|(^|_)cell(_?phone)?($|_))`)
var reCity = mustRe(`(?i)(^|_)(city|town)($|_)`)
var reCountry = mustRe(`(?i)(^|_)country($|_)`)
var reCountryCode = mustRe(`(?i)(^|_)(country_?(code|iso)|iso_?country|iso2|iso3|cc)($|_)`)
var reRegion = mustRe(`(?i)(^|_)(state|province|region|county|prefecture)($|_)`)
var rePostcode = mustRe(`(?i)(^|_)(zip|zip_?code|postal_?code|post_?code|postcode)($|_)`)
var reStreet = mustRe(`(?i)(^|_)(street|address_?line_?\d?|line_?[12]|addr_?\d)($|_)`)
var reAddr = mustRe(`(?i)(address|addr)`)
var reCompany = mustRe(`(?i)(company|organization|organisation|employer|brand|vendor|supplier)`)
var reJob = mustRe(`(?i)(job_?title|position|role_?name|occupation)`)
var reURL = mustRe(`(?i)(url|website|homepage|(^|_)link($|_)|(^|_)uri($|_))`)
var reHost = mustRe(`(?i)(^|_)(host|hostname|server_?name|fqdn)($|_)`)
var reIP = mustRe(`(?i)(^|_)(ip|ip_?addr|ip_?address|ipaddr|client_?ip|remote_?addr)($|_)`)
var reIPv6 = mustRe(`(?i)ipv6`)
var reMACName = mustRe(`(?i)(^|_)mac(_?addr(ess)?)?($|_)`)
var reUUIDName = mustRe(`(?i)(^|_)(uuid|guid)($|_)`)
var reULID = mustRe(`(?i)(^|_)ulid($|_)`)
var reSKU = mustRe(`(?i)(^|_)(sku|part_?(no|number)|item_?code|product_?code)($|_)`)
var reBarcode = mustRe(`(?i)(^|_)(ean|ean13|barcode|gtin|upc)($|_)`)
var reISBN = mustRe(`(?i)(^|_)isbn(13)?($|_)`)
var reCurrency = mustRe(`(?i)(^|_)(currency|ccy|currency_?code)($|_)`)
var reGender = mustRe(`(?i)(^|_)(gender|sex)($|_)`)
var reColor = mustRe(`(?i)(^|_)colou?r($|_)`)
var reSlug = mustRe(`(?i)(^|_)slug($|_)`)
var reToken = mustRe(`(?i)(token|api_?key|secret|session_?id|nonce)`)
var rePassword = mustRe(`(?i)(password|passwd|pass_?hash|pw_?hash)`)
var reHash = mustRe(`(?i)(hash|checksum|digest|sha1|sha256|md5|etag)`)
var reUA = mustRe(`(?i)user_?agent`)
var reMethod = mustRe(`(?i)(^|_)(http_?)?method($|_)`)
var reStatusCode = mustRe(`(?i)(status_?code|http_?status|response_?code)`)
var reMime = mustRe(`(?i)(mime|content_?type|media_?type)`)
var reProduct = mustRe(`(?i)(^|_)(product|item)(_?name)?($|_)`)
var reCategory = mustRe(`(?i)(^|_)(category|genre|department|segment)(_?name)?($|_)`)
var reTitle = mustRe(`(?i)(^|_)(title|subject|headline|caption)($|_)`)
var reProse = mustRe(`(?i)(description|comment|notes?|bio|body|summary|review|message|remarks|details|content|text)`)
var reMoney = mustRe(`(?i)(price|amount|cost|salary|balance|total|revenue|fee|wage|payment|charge|budget|income)`)
var reQty = mustRe(`(?i)(quantity|qty|(_|^)count$|_count($|_)|num_|_num$|number_of|stock|units)`)
var rePct = mustRe(`(?i)(pct|percent|percentage|discount|rate|ratio)`)
var reRating = mustRe(`(?i)(^|_)(rating|stars|score|grade)($|_)`)
var reAge = mustRe(`(?i)(^|_)age($|_)`)
var reYearName = mustRe(`(?i)(^|_)(year|yr)($|_)`)
var reLat = mustRe(`(?i)(^|_)(lat|latitude)($|_)`)
var reLon = mustRe(`(?i)(^|_)(lon|lng|long|longitude)($|_)`)
var reBirth = mustRe(`(?i)(birth|dob|born)`)
var reCreated = mustRe(`(?i)(created|inserted|registered|added|opened|placed|signed_?up|joined)(_?(at|on|date|time|ts))?($|_)`)
var reUpdated = mustRe(`(?i)(updated|modified|changed|edited|last_?seen|last_?login)(_?(at|on|date|time|ts))?($|_)`)
var reStatus = mustRe(`(?i)(^|_)(status|state)($|_)`)
var reStateOnly = mustRe(`(?i)(^|_)state($|_)`)
var reBool = mustRe(`(?i)(^is_|_?is_|^has_|enabled|active|flag|deleted$|_?bool$)`)
var reDevice = mustRe(`(?i)(device|sensor|series|node|host)_?id`)
var reMetric = mustRe(`(?i)(temperature|temp|cpu|memory|mem_|latency|usage|load|humidity|pressure|value|reading|metric)`)
var reVec = mustRe(`(?i)(embedding|vector|feature)`)

// ------------------------------------------------------------- choices and inference

// generatorChoices returns the combobox options for a column (most-relevant first). The
// inferred generator is always one of them.
func generatorChoices(c dgColumn, meta dgTableMeta) []string {
	base := []string{genAuto, genSkip}
	if hasDBDefault(c) {
		base = append(base, genDefault)
	}
	if c.Nullable {
		base = append(base, genNull)
	}
	base = append(base, genConstant)
	var head []string
	if c.FK != nil {
		head = append(head, genFK)
		if c.FK.Self && c.Nullable {
			head = append(head, genSelfTree)
		}
	}
	var own []string
	switch {
	case c.VectorDim > 0:
		own = []string{genVector}
	case len(c.Enum) > 0 && strings.EqualFold(c.UDT, "set"):
		own = []string{genSet, genEnum}
	case len(c.Enum) > 0:
		own = []string{genEnum, genWeighted}
	default:
		switch colKind(c) {
		case kInt:
			own = []string{genSeqInt, genRandInt, genNormal, genAge, genYear, genOneOf, genWeighted}
			if strings.Contains(strings.ToLower(c.UDT), "8") || strings.EqualFold(c.UDT, "bigint") {
				own = append(own, genRandBig)
			}
		case kFloat:
			own = []string{genDecimal, genPrice, genNormal, genPct, genLat, genLon, genRandInt, genTSMetric, genOneOf}
		case kBool:
			own = []string{genBool, genWeighted}
		case kDate:
			own = []string{genDate, genRecent, genDOB, genAfter}
		case kTimestamp:
			own = []string{genTimestamp, genRecent, genAfter, genTSTime, genDOB}
		case kTime:
			own = []string{genTimeOfDay}
		case kYear:
			own = []string{genYear}
		case kInterval:
			own = []string{genInterval}
		case kUUID:
			own = []string{genUuid, genUUID7}
		case kJSON:
			own = []string{genJSONObj, genText}
		case kNet:
			own = []string{genIP, genIPv6}
		case kMAC:
			own = []string{genMAC}
		case kBinary:
			own = []string{genBytes, genUUIDBin}
		case kBits:
			own = []string{genBits}
		case kGeo:
			own = []string{genGeoPoint}
		case kRange:
			own = []string{genRange}
		case kArray:
			own = []string{genArrayOf}
		case kXML:
			own = []string{genXML, genText}
		case kTSVector:
			own = []string{genText, genSentence}
		case kUnsupported:
			own = []string{genText}
		default: // text-ish
			own = []string{genFirstName, genLastName, genFullName, genUsername, genEmail, genPhone,
				genStreet, genAddress, genCity, genRegion, genPostcode, genCountry, genCountryCode,
				genCompany, genJobTitle, genURL, genHostname, genIP, genIPv6, genUuid, genULID, genSKU, genEAN13, genISBN,
				genCurrency, genGender, genColor, genProduct, genCategory, genSlug, genToken, genHexHash, genPwHash,
				genUserAgent, genHTTPMethod, genHTTPStatus, genMime, genTitle, genSentence, genParagraph, genText,
				genLorem, genPattern, genOneOf, genWeighted, genEnum, genTSDevice}
		}
	}
	// Computed from the row's other columns, for the kinds an expression can produce.
	switch colKind(c) {
	case kInt, kFloat, kBool, kDate, kTimestamp, kYear, kInterval, kText:
		if c.VectorDim == 0 {
			own = append(own, genExpr, genCopy)
		}
	}
	out := append(append(head, own...), base...)
	if inf := c.Generator; inf != "" && !hasStr(out, inf) {
		out = append([]string{inf}, out...)
	}
	return out
}

func hasStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// inferGenerator picks the best default generator for a column ("Auto-detect"). The kind
// is decided first; a name rule only picks among the kind's own generators.
func inferGenerator(c dgColumn, meta dgTableMeta) string {
	if c.IsGenerated || c.IsIdentity || strings.Contains(c.Default, "nextval(") {
		return genDefault
	}
	if c.FK != nil {
		if c.FK.Self && c.Nullable {
			return genSelfTree
		}
		return genFK
	}
	if c.VectorDim > 0 {
		return genVector
	}
	if len(c.Enum) > 0 {
		if strings.EqualFold(c.UDT, "set") {
			return genSet
		}
		return genEnum
	}
	n := c.Name
	kind := colKind(c)
	if meta.IsHypertable && n == meta.TimeColumn {
		return genTSTime
	}
	if c.Check != nil {
		if len(c.Check.Values) > 0 && kind != kBool {
			return genOneOf
		}
		if c.Check.Pattern != "" && kind == kText {
			if _, err := parsePattern(c.Check.Pattern); err == nil {
				return genPattern
			}
		}
	}
	switch kind {
	case kUnsupported:
		return genDefault
	case kBool:
		return genBool
	case kUUID:
		return genUuid
	case kJSON:
		return genJSONObj
	case kNet:
		if reIPv6.MatchString(n) {
			return genIPv6
		}
		return genIP
	case kMAC:
		return genMAC
	case kYear:
		return genYear
	case kTime:
		return genTimeOfDay
	case kInterval:
		return genInterval
	case kBinary:
		if c.CharLen == 16 && reUUIDName.MatchString(n) {
			return genUUIDBin
		}
		return genBytes
	case kBits:
		return genBits
	case kGeo:
		return genGeoPoint
	case kRange:
		return genRange
	case kArray:
		return genArrayOf
	case kXML:
		return genXML
	case kTSVector:
		return genText
	case kDate:
		if reBirth.MatchString(n) {
			return genDOB
		}
		return genDate
	case kTimestamp:
		if reUpdated.MatchString(n) && createdColumn(meta, c.Name) != "" {
			return genAfter
		}
		if reCreated.MatchString(n) || reUpdated.MatchString(n) {
			return genRecent
		}
		if reBirth.MatchString(n) {
			return genDOB
		}
		return genTimestamp
	case kInt:
		switch {
		case (c.IsUnique || c.IsPrimaryKey && len(pkCols(meta)) == 1) && c.FK == nil:
			return genSeqInt
		case reAge.MatchString(n):
			return genAge
		case reYearName.MatchString(n):
			return genYear
		case reQty.MatchString(n), rePct.MatchString(n), reRating.MatchString(n):
			return genRandInt // ranges set by defaultIntRange
		case strings.Contains(strings.ToLower(c.UDT), "8") || strings.EqualFold(c.UDT, "bigint"):
			return genRandBig
		}
		return genRandInt
	case kFloat:
		switch {
		case reLat.MatchString(n):
			return genLat
		case reLon.MatchString(n):
			return genLon
		case reMoney.MatchString(n):
			return genPrice
		case rePct.MatchString(n):
			return genPct
		case reMetric.MatchString(n) || reVec.MatchString(n):
			return genTSMetric
		}
		return genDecimal
	}
	// Text.
	switch {
	case reEmail.MatchString(n):
		return genEmail
	case reFirst.MatchString(n):
		return genFirstName
	case reLast.MatchString(n):
		return genLastName
	case reUser.MatchString(n):
		return genUsername
	case rePhone.MatchString(n):
		return genPhone
	case reCountryCode.MatchString(n) || (reCountry.MatchString(n) && c.CharLen > 0 && c.CharLen <= 3):
		return genCountryCode
	case reCountry.MatchString(n):
		return genCountry
	case reCity.MatchString(n):
		return genCity
	case reStateOnly.MatchString(n) && c.CharLen > 0 && c.CharLen <= 3:
		return genRegion
	case reRegion.MatchString(n) && !reStatus.MatchString(n):
		return genRegion
	case rePostcode.MatchString(n):
		return genPostcode
	case reStreet.MatchString(n):
		return genStreet
	case reIPv6.MatchString(n):
		return genIPv6
	case reIP.MatchString(n):
		return genIP
	case reMACName.MatchString(n):
		return genMAC
	case reUUIDName.MatchString(n):
		return genUuid
	case reULID.MatchString(n):
		return genULID
	case reURL.MatchString(n):
		return genURL
	case reHost.MatchString(n):
		return genHostname
	case reAddr.MatchString(n):
		return genAddress
	case reCompany.MatchString(n):
		return genCompany
	case reJob.MatchString(n):
		return genJobTitle
	case reSKU.MatchString(n):
		return genSKU
	case reBarcode.MatchString(n):
		return genEAN13
	case reISBN.MatchString(n):
		return genISBN
	case reCurrency.MatchString(n):
		return genCurrency
	case reGender.MatchString(n):
		return genGender
	case reColor.MatchString(n):
		return genColor
	case reSlug.MatchString(n):
		return genSlug
	case rePassword.MatchString(n):
		return genPwHash
	case reToken.MatchString(n):
		return genToken
	case reHash.MatchString(n):
		return genHexHash
	case reUA.MatchString(n):
		return genUserAgent
	case reStatusCode.MatchString(n):
		return genHTTPStatus
	case reMethod.MatchString(n):
		return genHTTPMethod
	case reMime.MatchString(n):
		return genMime
	case reProduct.MatchString(n):
		return genProduct
	case reCategory.MatchString(n):
		return genCategory
	case reTitle.MatchString(n):
		return genTitle
	case reProse.MatchString(n):
		if isTextLong(c) && (c.CharLen == 0 || c.CharLen >= 400) {
			return genParagraph
		}
		return genSentence
	case reName.MatchString(n):
		return genFullName
	case reStatus.MatchString(n):
		return genEnum // no labels: the status words that fit the column
	case reDevice.MatchString(n):
		return genTSDevice
	case reBool.MatchString(n):
		return genBool
	}
	if isTextLong(c) && c.CharLen != 0 && c.CharLen >= 200 || strings.EqualFold(c.UDT, "text") {
		return genSentence
	}
	return genText
}

// createdColumn is the name of the table's creation-time column other than skip, or "".
func createdColumn(meta dgTableMeta, skip string) string {
	for _, c := range meta.Columns {
		if c.Name != skip && reCreated.MatchString(c.Name) {
			k := colKind(c)
			if k == kTimestamp || k == kDate {
				return c.Name
			}
		}
	}
	return ""
}

func pkCols(meta dgTableMeta) []string {
	var out []string
	for _, c := range meta.Columns {
		if c.IsPrimaryKey {
			out = append(out, c.Name)
		}
	}
	return out
}

// defaultIntRange is the default min and max for a random integer, from the name and the type.
func defaultIntRange(c dgColumn) (float64, float64) {
	hi := intMax(c)
	lo := 0.0
	n := c.Name
	switch {
	case reRating.MatchString(n):
		if hi >= 5 {
			return 1, 5
		}
	case rePct.MatchString(n):
		return 0, math.Min(100, hi)
	case reQty.MatchString(n):
		return 0, math.Min(1000, hi)
	}
	if c.Check != nil {
		if c.Check.Min != nil {
			lo = *c.Check.Min
			if c.Check.MinExcl {
				lo++
			}
		}
		if c.Check.Max != nil {
			hi = *c.Check.Max
			if c.Check.MaxExcl {
				hi--
			}
			if lo > hi {
				lo = hi
			}
		} else if lo >= hi {
			hi = lo + intMax(c)
		}
	}
	return lo, hi
}

// ------------------------------------------------------------- value generation

// genCtx is the state of one batch of rows: its random source, the sampled foreign keys, the
// row index, and the per-row person and location that keep related columns consistent.
type genCtx struct {
	rng    *rand.Rand
	fk     map[string][][]string // FK constraint → sampled tuples of literals
	row    int64                 // globally unique row index (sequential ints, timestamps, uniqueness)
	uniq   string                // per-job nonce for unique-column values
	engine string                // "postgres" | "mysql" | "mongodb"
	now    time.Time             // the job's "now"; dates are generated relative to it
	// time-series
	tsStart  time.Time
	tsStep   time.Duration
	deviceID string
	// per row
	person  *personRec
	loc     *locationRec
	times   map[string]time.Time
	fkPick  map[string]int
	tuplePk map[string]int // perm-group → chosen combination (composite unique keys)
	// perm groups: constraint → (group id, radix position) for composite unique FK keys
	permGroups map[string]permRef
	permSizes  map[int][]int
	// permFree, when set for a group, lists the combinations the table does not hold yet;
	// rows take those instead of all of them.
	permFree  map[int][]int64
	rowsTotal int64
	// fkDist: how a foreign key spreads over its sampled parents (absent: evenly).
	fkDist map[string]*fkDist
}

type permRef struct{ group, pos int }

type personRec struct{ First, Last, Gender string }

// beginRow resets the per-row state.
func (ctx *genCtx) beginRow(row int64) {
	ctx.row = row
	ctx.person, ctx.loc = nil, nil
	if ctx.times != nil {
		clear(ctx.times)
	}
	if ctx.fkPick != nil {
		clear(ctx.fkPick)
	}
	if ctx.tuplePk != nil {
		clear(ctx.tuplePk)
	}
}

func (ctx *genCtx) nowT() time.Time {
	if ctx.now.IsZero() {
		return time.Now().UTC()
	}
	return ctx.now
}

func (ctx *genCtx) getPerson() *personRec {
	if ctx.person == nil {
		r := ctx.rng
		p := &personRec{Last: pick(r, lastNames)}
		switch x := r.Intn(100); {
		case x < 49:
			p.First, p.Gender = pick(r, firstNamesF), "F"
		case x < 98:
			p.First, p.Gender = pick(r, firstNamesM), "M"
		default:
			p.First, p.Gender = pick(r, firstNames), "X"
		}
		ctx.person = p
	}
	return ctx.person
}

func (ctx *genCtx) getLoc() *locationRec {
	if ctx.loc == nil {
		l := locations[ctx.rng.Intn(len(locations))]
		ctx.loc = &l
	}
	return ctx.loc
}

func (ctx *genCtx) setTime(col string, t time.Time) {
	if ctx.times == nil {
		ctx.times = map[string]time.Time{}
	}
	ctx.times[col] = t
}

// lit renders a string literal for the engine: MySQL treats a backslash as an escape.
func (ctx *genCtx) lit(s string) string { return sqlLitFor(ctx.engine, s) }

// sqlLitFor renders a string literal for an engine.
func sqlLitFor(engine, s string) string {
	if engine == "mysql" {
		s = strings.ReplaceAll(s, `\`, `\\`)
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// colGen is a resolved per-column generator (id + options + column meta).
type colGen struct {
	col  dgColumn
	gen  string
	opts map[string]any
	// set up by resolveColGens
	seqStart    int64 // Sequential integer's start when the option is not given (MAX+1)
	forceUnique bool  // a member of a composite unique key that carries the uniqueness token
	shortTok    bool  // the column is too short for the job prefix: the token is the row number alone…
	tokOffset   int64 // …counted from here (the table's row count), so runs do not collide
	tokWidth    int   // the row number's width in base 36, so every token is the same length
	// tokFree, for a unique column of at most four characters, is every value of its full
	// width (as a base-36 number) the table does not hold yet, compared without case; each
	// row takes one, so a run never repeats a code already there (LON, lon).
	tokFree []int64
	// valFree, for a unique column limited to a list of values (an ENUM, a CHECK … IN), is
	// the values the table does not hold yet; each row takes a different one.
	valFree []string
	elem    *colGen
}

func (g colGen) optF(k string, def float64) float64 {
	if v, ok := g.opts[k]; ok {
		switch x := v.(type) {
		case float64:
			return x
		case int:
			return float64(x)
		case int64:
			return float64(x)
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
				return f
			}
		}
	}
	return def
}

func (g colGen) hasOpt(k string) bool {
	v, ok := g.opts[k]
	if !ok || v == nil {
		return false
	}
	if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
		return false
	}
	return true
}

func (g colGen) optS(k, def string) string {
	if v, ok := g.opts[k]; ok {
		switch x := v.(type) {
		case string:
			if x != "" {
				return x
			}
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(x)
		}
	}
	return def
}

// uniqueCapable is true for generators whose values need the uniqueness token on a unique
// text column (uuids, tokens and hashes are unique by construction).
func uniqueCapable(gen string) bool {
	switch gen {
	case genConstant, genUuid, genUUID7, genULID, genToken, genHexHash, genPwHash, genEnum, genOneOf, genWeighted,
		genSet, genFK, genNull, genDefault, genBool, genGender, genSelfTree:
		return false
	}
	return true
}

// needsToken is true when the column's values must be made unique with the token.
func (g colGen) needsToken() bool {
	if !uniqueCapable(g.gen) {
		return false
	}
	if g.forceUnique {
		return true
	}
	return g.col.IsUnique && colKind(g.col) == kText
}

// uniqueToken is the token for row: the job nonce and the row index in base 36.
func uniqueToken(nonce string, row int64) string { return nonce + strconv.FormatInt(row, 36) }

// value returns a SQL literal for one row (or "NULL"/"DEFAULT"), enforcing uniqueness for
// UNIQUE / PRIMARY KEY text columns by embedding a per-job nonce and the row index. The
// token goes inside the column's length: the value is shortened to make room for it.
func (g colGen) value(ctx *genCtx) string {
	if g.gen == genExpr || g.gen == genCopy {
		return "NULL" // filled in by evalColExprs once the row's other columns are there
	}
	if n := int64(len(g.valFree)); n > 0 {
		return ctx.lit(g.valFree[permute(ctx.row%n, n)])
	}
	lit := g.valueRaw(ctx)
	if g.needsToken() && strings.HasPrefix(lit, "'") && strings.HasSuffix(lit, "'") {
		inner := strings.ReplaceAll(lit[1:len(lit)-1], "''", "'")
		if ctx.engine == "mysql" {
			inner = strings.ReplaceAll(inner, `\\`, `\`)
		}
		// Every token of a job has the same width: a shorter token after a longer prefix could
		// otherwise spell a longer one ("pap"+"au" = "pa"+"pau").
		if len(g.tokFree) > 0 {
			n := int64(len(g.tokFree))
			return ctx.lit(padTok(strconv.FormatInt(g.tokFree[permute(ctx.row%n, n)], 36), g.col.CharLen))
		}
		num := strconv.FormatInt(ctx.row+g.tokOffset, 36)
		if len(num) < g.tokWidth {
			num = strings.Repeat("0", g.tokWidth-len(num)) + num
		}
		tok := ctx.uniq + num
		if g.shortTok {
			tok = num
		}
		return ctx.lit(withToken(inner, g.gen, tok, g.col.CharLen))
	}
	return lit
}

// freeValues is the allowed values not among existing (compared without case when fold).
func freeValues(allowed, existing []string, fold bool) []string {
	key := func(v string) string {
		if fold {
			return strings.ToLower(v)
		}
		return v
	}
	used := map[string]bool{}
	for _, v := range existing {
		used[key(v)] = true
	}
	var free []string
	for _, v := range allowed {
		if !used[key(v)] {
			free = append(free, v)
			used[key(v)] = true
		}
	}
	return free
}

// allowedValues is the list a column is limited to: its ENUM labels or its CHECK's IN list.
func allowedValues(c dgColumn) []string {
	if len(c.Enum) > 0 && !strings.HasPrefix(strings.ToLower(c.DataType), "set") {
		return c.Enum
	}
	if c.Check != nil && c.Check.Handled && len(c.Check.Values) > 0 {
		return c.Check.Values
	}
	return nil
}

// padTok left-pads a base-36 token with zeros to width.
func padTok(s string, width int) string {
	if len(s) < width {
		return strings.Repeat("0", width-len(s)) + s
	}
	return s
}

// freeTokens lists the values of exactly width base-36 characters (width at most 4) that are
// not among existing, compared without case.
func freeTokens(width int, existing []string) []int64 {
	used := map[int64]bool{}
	for _, v := range existing {
		if len(v) != width {
			continue
		}
		if n, err := strconv.ParseInt(strings.ToLower(v), 36, 64); err == nil {
			used[n] = true
		}
	}
	total := int64(1)
	for i := 0; i < width; i++ {
		total *= 36
	}
	free := make([]int64, 0, total-int64(len(used)))
	for k := int64(0); k < total; k++ {
		if !used[k] {
			free = append(free, k)
		}
	}
	return free
}

// withToken puts tok into s so the result fits limit (0 = no limit): before the '@' of an
// email, else at the end.
func withToken(s, gen, tok string, limit int) string {
	if gen == genEmail {
		if at := strings.IndexByte(s, '@'); at > 0 {
			local, dom := s[:at], s[at:]
			if limit > 0 {
				room := limit - len(dom) - len(tok)
				if room < 1 {
					return fitRunes(tok+dom, limit)
				}
				local = fitRunes(local, room)
			}
			return local + tok + dom
		}
	}
	if limit > 0 {
		room := limit - len(tok)
		if room <= 0 {
			return fitRunes(tok, limit)
		}
		s = fitRunes(s, room)
	}
	return s + tok
}

// fitRunes cuts s to at most n bytes without splitting a character.
func fitRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

// clip truncates a quoted string literal to the column's char length.
func clip(lit string, c dgColumn) string {
	if c.CharLen <= 0 || len(lit) <= c.CharLen+2 {
		return lit
	}
	inner := strings.ReplaceAll(strings.Trim(lit, "'"), "''", "'")
	if len([]rune(inner)) <= c.CharLen {
		return lit
	}
	r := []rune(inner)
	return sqlLit(string(r[:c.CharLen]))
}

// clipS cuts a string to the column's length.
func clipS(s string, c dgColumn) string {
	if c.CharLen <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= c.CharLen {
		return s
	}
	return string(r[:c.CharLen])
}

// fracDigits is the fractional-second precision a temporal column's type declares.
func fracDigits(c dgColumn) int {
	dt := strings.ToLower(c.DataType)
	i := strings.Index(dt, "(")
	if i < 0 {
		return 0
	}
	j := strings.Index(dt[i:], ")")
	if j < 0 {
		return 0
	}
	n, _ := strconv.Atoi(dt[i+1 : i+j])
	if n > 6 {
		n = 6
	}
	return n
}

// fmtTS formats a timestamp for the column (fractional seconds when declared, a zone for
// timestamptz).
func fmtTS(c dgColumn, t time.Time, r *rand.Rand) string {
	s := t.UTC().Format("2006-01-02 15:04:05")
	if n := fracDigits(c); n > 0 {
		frac := fmt.Sprintf("%06d", r.Intn(1_000_000))
		s += "." + frac[:n]
	}
	if strings.EqualFold(c.UDT, "timestamptz") {
		s += "+00"
	}
	return s
}

// window is the default span for generated dates: the five years before now.
func (ctx *genCtx) window() (time.Time, time.Time) {
	now := ctx.nowT()
	return now.AddDate(-5, 0, 0), now
}

func randBetween(r *rand.Rand, a, b time.Time) time.Time {
	d := b.Sub(a)
	if d <= 0 {
		return a
	}
	return a.Add(time.Duration(r.Int63n(int64(d))))
}

// timeWindow is the from/to of a time generator: options from/to (dates, or relative like
// -90d, -2y), a partition's bounds, else the default window.
func (g colGen) timeWindow(ctx *genCtx) (time.Time, time.Time) {
	from, to := ctx.window()
	if pb := g.col.Partition; pb != nil && len(pb.TimeRanges) > 0 {
		// A partition first, then a time inside it, so every row has a partition to go to.
		rg := pb.TimeRanges[ctx.rng.Intn(len(pb.TimeRanges))]
		from, to = rg[0], rg[1].Add(-time.Second)
		if !to.After(from) {
			to = from
		}
		return from, to
	}
	if v := g.optS("from", ""); v != "" {
		if t, ok := parseWhen(v, ctx.nowT()); ok {
			from = t
		}
	}
	if v := g.optS("to", ""); v != "" {
		if t, ok := parseWhen(v, ctx.nowT()); ok {
			to = t
		}
	}
	if !to.After(from) {
		to = from.Add(24 * time.Hour)
	}
	return from, to
}

// parseWhen reads a date, a timestamp, "now", or a relative offset such as -90d, -6m, -2y, +1w.
func parseWhen(s string, now time.Time) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if strings.EqualFold(s, "now") || strings.EqualFold(s, "today") {
		return now, true
	}
	if (s[0] == '-' || s[0] == '+') && len(s) >= 3 {
		n, err := strconv.Atoi(s[1 : len(s)-1])
		if err == nil {
			if s[0] == '-' {
				n = -n
			}
			switch s[len(s)-1] {
			case 'd':
				return now.AddDate(0, 0, n), true
			case 'w':
				return now.AddDate(0, 0, 7*n), true
			case 'm':
				return now.AddDate(0, n, 0), true
			case 'y':
				return now.AddDate(n, 0, 0), true
			case 'h':
				return now.Add(time.Duration(n) * time.Hour), true
			}
		}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// valueRaw returns a SQL literal for one row (or "NULL"/"DEFAULT").
func (g colGen) valueRaw(ctx *genCtx) string {
	if g.col.Nullable {
		if p := g.optF("nullPct", 0); p > 0 && ctx.rng.Float64()*100 < p {
			return "NULL"
		}
	}
	gen := g.gen
	if gen == genAuto || gen == "" {
		gen = inferGenerator(g.col, dgTableMeta{})
	}
	c := g.col
	r := ctx.rng
	q := ctx.lit
	// A partition key takes a value its partitions accept.
	if pb := c.Partition; pb != nil && gen != genConstant && gen != genNull && gen != genDefault {
		if len(pb.Values) > 0 {
			return g.typedLit(ctx, pick(r, pb.Values))
		}
		if len(pb.IntRanges) > 0 && colKind(c) == kInt {
			rg := pb.IntRanges[r.Intn(len(pb.IntRanges))]
			return strconv.FormatInt(rg[0]+r.Int63n(maxI(rg[1]-rg[0], 1)), 10)
		}
	}
	switch gen {
	case genDefault:
		return "DEFAULT"
	case genNull, genSelfTree:
		return "NULL"
	case genConstant:
		return constantLit(ctx.engine, c, g.optS("value", ""))
	case genSeqInt:
		start := g.seqStart
		if g.hasOpt("start") {
			start = int64(g.optF("start", 1))
		}
		if start == 0 && !g.hasOpt("start") {
			start = 1
		}
		return strconv.FormatInt(start+ctx.row*int64(math.Max(1, g.optF("step", 1))), 10)
	case genRandInt:
		dlo, dhi := defaultIntRange(c)
		lo, hi := int64(g.optF("min", dlo)), int64(g.optF("max", dhi))
		return strconv.FormatInt(lo+r.Int63n(maxI(hi-lo+1, 1)), 10)
	case genRandBig:
		lo, hi := int64(g.optF("min", 0)), int64(g.optF("max", intMax(c)))
		return strconv.FormatInt(lo+r.Int63n(maxI(hi-lo+1, 1)), 10)
	case genAge:
		lo, hi := int64(g.optF("min", 18)), int64(g.optF("max", 80))
		return strconv.FormatInt(lo+r.Int63n(maxI(hi-lo+1, 1)), 10)
	case genYear:
		lo, hi := int64(g.optF("min", 1970)), int64(g.optF("max", float64(ctx.nowT().Year())))
		if strings.EqualFold(c.UDT, "year") {
			lo, hi = maxI(lo, 1901), minI(hi, 2155)
		}
		return strconv.FormatInt(lo+r.Int63n(maxI(hi-lo+1, 1)), 10)
	case genNormal:
		mean := g.optF("mean", 100)
		sd := g.optF("stddev", mean/4)
		v := mean + r.NormFloat64()*sd
		if g.hasOpt("min") {
			v = math.Max(v, g.optF("min", 0))
		}
		if g.hasOpt("max") {
			v = math.Min(v, g.optF("max", 0))
		}
		if colKind(c) == kInt {
			return strconv.FormatInt(int64(math.Round(v)), 10)
		}
		return g.fmtDec(v)
	case genDecimal:
		lo, hi := g.decRange(0, decMax(c))
		return g.fmtDec(lo + r.Float64()*(hi-lo))
	case genPrice:
		lo, hi := g.decRange(1, math.Min(2500, decMax(c)))
		median := g.optF("median", math.Min(35, (lo+hi)/2))
		v := median * math.Exp(r.NormFloat64()*0.9)
		v = math.Min(math.Max(v, lo), hi)
		if c.NumScale != 0 || c.NumPrecision == 0 {
			// Prices end in .99, .49 or .00 most of the time.
			whole := math.Floor(v)
			switch r.Intn(4) {
			case 0:
				v = whole + 0.99
			case 1:
				v = whole + 0.49
			case 2:
				v = whole
			}
			v = math.Min(v, hi)
		}
		return g.fmtDec(v)
	case genPct:
		lo, hi := g.decRange(0, math.Min(100, decMax(c)))
		return g.fmtDec(lo + r.Float64()*(hi-lo))
	case genLat, genLon:
		l := ctx.getLoc()
		v := l.Lat
		lim := 90.0
		if gen == genLon {
			v, lim = l.Lon, 180
		}
		v += (r.Float64() - 0.5) * 0.2
		v = math.Max(-lim, math.Min(lim, v))
		if m := decCap(c); v > m {
			v = m
		}
		return g.fmtDec(v)
	case genBool:
		if p := g.optF("truePct", 50); r.Float64()*100 < p {
			if colKind(c) == kText {
				return q("true")
			}
			if ctx.engine == "mysql" {
				return "1"
			}
			return "true"
		}
		if colKind(c) == kText {
			return q("false")
		}
		if ctx.engine == "mysql" {
			return "0"
		}
		return "false"
	case genUuid:
		return q(randUUID(r))
	case genUUID7:
		return q(uuid7(r, randBetween(r, ctx.nowT().AddDate(-1, 0, 0), ctx.nowT())))
	case genULID:
		return clip(q(ulid(r, randBetween(r, ctx.nowT().AddDate(-1, 0, 0), ctx.nowT()))), c)
	case genFirstName:
		return clip(q(ctx.getPerson().First), c)
	case genLastName:
		return clip(q(ctx.getPerson().Last), c)
	case genFullName:
		p := ctx.getPerson()
		return clip(q(p.First+" "+p.Last), c)
	case genGender:
		gd := ctx.getPerson().Gender
		if c.CharLen == 0 || c.CharLen > 6 {
			gd = map[string]string{"F": "female", "M": "male", "X": "other"}[gd]
		}
		return clip(q(gd), c)
	case genUsername:
		p := ctx.getPerson()
		return clip(q(slugify(p.First[:1]+p.Last)+strconv.Itoa(r.Intn(1000))), c)
	case genEmail:
		p := ctx.getPerson()
		return clip(q(emailFor(r, p.First, p.Last)), c)
	case genPhone:
		return clip(q(phoneFor(r, ctx.getLoc().Country)), c)
	case genCity:
		return clip(q(ctx.getLoc().City), c)
	case genRegion:
		l := ctx.getLoc()
		if c.CharLen > 0 && c.CharLen <= 3 {
			return clip(q(l.RegionCode), c)
		}
		return clip(q(l.Region), c)
	case genPostcode:
		l := ctx.getLoc()
		p := l.Country.Postal
		if p == "" {
			p = "[0-9]{5}"
		}
		return clip(q(patternString(r, p)), c)
	case genCountry:
		return clip(q(ctx.getLoc().Country.Name), c)
	case genCountryCode:
		l := ctx.getLoc()
		if c.CharLen == 3 || g.optS("format", "") == "iso3" {
			return q(l.Country.ISO3)
		}
		return q(l.Country.ISO2)
	case genCurrency:
		if c.CharLen > 0 && c.CharLen < 3 {
			return clip(q(pick(r, currencies)), c)
		}
		return q(ctx.getLoc().Country.Currency)
	case genStreet:
		return clip(q(fmt.Sprintf("%d %s", 1+r.Intn(9999), pick(r, streets))), c)
	case genAddress:
		l := ctx.getLoc()
		return clip(q(fmt.Sprintf("%d %s, %s", 1+r.Intn(9999), pick(r, streets), l.City)), c)
	case genCompany:
		return clip(q(pick(r, companies)), c)
	case genJobTitle:
		return clip(q(pick(r, jobTitles)), c)
	case genURL:
		return clip(q("https://"+sampleDomain(r)+"/"+pick(r, words)), c)
	case genHostname:
		return clip(q(fmt.Sprintf("%s-%02d.%s", pick(r, hostWords), 1+r.Intn(40), sampleDomain(r))), c)
	case genIP:
		return q(fmt.Sprintf("%d.%d.%d.%d", 1+r.Intn(223), r.Intn(256), r.Intn(256), 1+r.Intn(254)))
	case genIPv6:
		return q(fmt.Sprintf("2001:db8:%x:%x:%x:%x:%x:%x", r.Intn(65536), r.Intn(65536), r.Intn(65536), r.Intn(65536), r.Intn(65536), r.Intn(65536)))
	case genMAC:
		n := 6
		if strings.EqualFold(c.UDT, "macaddr8") {
			n = 8
		}
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf("%02x", r.Intn(256))
		}
		return clip(q(strings.Join(parts, ":")), c)
	case genDate:
		from, to := g.timeWindow(ctx)
		t := randBetween(r, from, to)
		ctx.setTime(c.Name, t)
		return q(t.Format("2006-01-02"))
	case genRecent:
		// Skewed towards now: a cubed uniform over the window.
		from, to := g.timeWindow(ctx)
		if !g.hasOpt("from") && (g.col.Partition == nil || len(g.col.Partition.TimeRanges) == 0) {
			from = to.AddDate(-3, 0, 0)
		}
		u := r.Float64()
		t := to.Add(-time.Duration(u * u * u * float64(to.Sub(from))))
		ctx.setTime(c.Name, t)
		return g.timeLit(ctx, t)
	case genDOB:
		lo, hi := g.optF("minAge", 18), g.optF("maxAge", 80)
		now := ctx.nowT()
		t := randBetween(r, now.AddDate(-int(hi), 0, 0), now.AddDate(-int(lo), 0, 0))
		ctx.setTime(c.Name, t)
		return g.timeLit(ctx, t)
	case genAfter:
		src := g.optS("col", "")
		base, ok := ctx.times[src]
		if !ok {
			from, to := g.timeWindow(ctx)
			base = randBetween(r, from, to)
		}
		maxDays := g.optF("maxDays", 90)
		d := time.Duration(r.ExpFloat64() * maxDays / 4 * 24 * float64(time.Hour))
		if d > time.Duration(maxDays*24*float64(time.Hour)) {
			d = time.Duration(maxDays * 24 * float64(time.Hour))
		}
		t := base.Add(d)
		if now := ctx.nowT(); t.After(now) {
			t = now
		}
		if t.Before(base) {
			t = base
		}
		ctx.setTime(c.Name, t)
		return g.timeLit(ctx, t)
	case genTimestamp:
		from, to := g.timeWindow(ctx)
		t := randBetween(r, from, to)
		ctx.setTime(c.Name, t)
		return g.timeLit(ctx, t)
	case genTSTime:
		t := ctx.tsStart.Add(time.Duration(ctx.row) * ctx.tsStep)
		return q(fmtTS(c, t, r))
	case genTimeOfDay:
		secs := r.Intn(86400)
		s := fmt.Sprintf("%02d:%02d:%02d", secs/3600, secs/60%60, secs%60)
		if n := fracDigits(c); n > 0 {
			s += "." + fmt.Sprintf("%06d", r.Intn(1_000_000))[:n]
		}
		if strings.EqualFold(c.UDT, "timetz") {
			s += "+00"
		}
		return q(s)
	case genInterval:
		d := r.Intn(int(g.optF("maxDays", 30)) + 1)
		return q(fmt.Sprintf("%d days %02d:%02d:%02d", d, r.Intn(24), r.Intn(60), r.Intn(60)))
	case genTSMetric:
		lo, hi := g.optF("min", 0), g.optF("max", 100)
		v := lo + (hi-lo)*(0.5+0.5*math.Sin(float64(ctx.row)/20.0)) + r.Float64()*2
		return g.fmtDec(v)
	case genTSDevice:
		n := int(g.optF("devices", 100))
		if n < 1 {
			n = 1
		}
		return clip(q(fmt.Sprintf("device-%04d", r.Intn(n))), c)
	case genJSONObj:
		obj := fmt.Sprintf(`{"id":%d,"name":%q,"active":%v}`, r.Intn(100000), ctx.getPerson().First, r.Intn(2) == 0)
		if ctx.engine == "mysql" {
			return q(obj)
		}
		if strings.EqualFold(c.UDT, "jsonb") {
			return q(obj) + "::jsonb"
		}
		return q(obj) + "::json"
	case genXML:
		return q(fmt.Sprintf("<item><id>%d</id><name>%s</name></item>", r.Intn(100000), pick(r, words)))
	case genText:
		return clip(q(pick(r, words)+" "+pick(r, words)+" "+pick(r, words)), c)
	case genLorem:
		return clip(q(lorem(r, 3+r.Intn(10))), c)
	case genSentence:
		return clip(q(sentence(r, 4, 12)), c)
	case genParagraph:
		return clip(q(paragraph(r, 2, 5)), c)
	case genTitle:
		return clip(q(titleCase(strings.TrimSuffix(sentence(r, 2, 6), "."))), c)
	case genProduct:
		return clip(q(pick(r, productAdjectives)+" "+pick(r, productNouns)), c)
	case genCategory:
		return clip(q(pick(r, categoryWords)), c)
	case genColor:
		return clip(q(pick(r, colorNames)), c)
	case genSlug:
		return clip(q(slugify(sentence(r, 2, 5))), c)
	case genSKU:
		return clip(q(patternString(r, g.optS("pattern", "[A-Z]{3}-[0-9]{5}"))), c)
	case genEAN13:
		return q(ean13(r))
	case genISBN:
		return q(isbn13(r))
	case genToken:
		n := int(g.optF("len", 32))
		if c.CharLen > 0 && n > c.CharLen {
			n = c.CharLen
		}
		return q(randHexStr(r, n))
	case genHexHash:
		n := 64
		if c.CharLen > 0 && c.CharLen < n {
			n = c.CharLen
		}
		if c.CharLen == 32 {
			n = 32
		}
		return q(randHexStr(r, n))
	case genPwHash:
		return clip(q("$2b$12$"+randBase64ish(r, 53)), c)
	case genUserAgent:
		return clip(q(pick(r, userAgents)), c)
	case genHTTPMethod:
		return clip(q(pick(r, httpMethods)), c)
	case genHTTPStatus:
		s := pick(r, httpStatuses)
		if colKind(c) == kInt {
			return s
		}
		return q(s)
	case genMime:
		return clip(q(pick(r, mimeTypes)), c)
	case genPattern:
		p := g.optS("pattern", "")
		if p == "" && c.Check != nil {
			p = c.Check.Pattern
		}
		if p == "" {
			p = "[A-Z]{3}[0-9]{4}"
		}
		return clip(q(patternString(r, p)), c)
	case genOneOf:
		vals := g.listOpt("values")
		if len(vals) == 0 && c.Check != nil {
			vals = c.Check.Values
		}
		if len(vals) == 0 {
			vals = fittingStatuses(c)
		}
		return g.typedLit(ctx, pick(r, vals))
	case genWeighted:
		vals, wts := g.weightedOpt()
		if len(vals) == 0 {
			if len(c.Enum) > 0 {
				vals = c.Enum
			} else if colKind(c) == kBool {
				vals = []string{"true", "false"}
			} else {
				vals = fittingStatuses(c)
			}
			wts = zipfWeights(len(vals))
		}
		return g.typedLit(ctx, vals[weightedPick(r, wts)])
	case genEnum:
		if len(c.Enum) > 0 {
			return q(pick(r, c.Enum))
		}
		return clip(q(pick(r, fittingStatuses(c))), c)
	case genSet:
		if len(c.Enum) == 0 {
			return q("")
		}
		var picked []string
		for _, m := range c.Enum {
			if r.Intn(3) == 0 {
				picked = append(picked, m)
			}
		}
		if len(picked) == 0 {
			picked = []string{pick(r, c.Enum)}
		}
		return q(strings.Join(picked, ","))
	case genFK:
		return ctx.fkValue(c)
	case genVector:
		dim := int(g.optF("dim", float64(c.VectorDim)))
		if dim <= 0 {
			dim = 3
		}
		lo, hi := g.optF("min", -1), g.optF("max", 1)
		var b strings.Builder
		b.WriteByte('[')
		for i := 0; i < dim; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatFloat(lo+r.Float64()*(hi-lo), 'f', 6, 64))
		}
		b.WriteByte(']')
		// MySQL 9's VECTOR (Percona Server 9.7 indexes it): the text form goes through
		// TO_VECTOR. Such a value has no plain text a LOAD DATA file could carry, so a bulk
		// fill of the table inserts its rows instead.
		if ctx.engine == "mysql" {
			return "TO_VECTOR(" + ctx.lit(b.String()) + ")"
		}
		cast := "::vector"
		if strings.EqualFold(c.UDT, "halfvec") {
			cast = "::halfvec"
		}
		return sqlLit(b.String()) + cast
	case genBytes, genUUIDBin:
		var b []byte
		if gen == genUUIDBin {
			b = make([]byte, 16)
			r.Read(b)
		} else {
			n := int(g.optF("len", 0))
			if n <= 0 {
				switch {
				case strings.EqualFold(c.UDT, "binary") && c.CharLen > 0:
					n = c.CharLen
				case c.CharLen > 0:
					n = 1 + r.Intn(min(c.CharLen, 64))
				default:
					n = 16 + r.Intn(49)
				}
			}
			if c.CharLen > 0 && n > c.CharLen {
				n = c.CharLen
			}
			b = make([]byte, n)
			r.Read(b)
		}
		if ctx.engine == "mysql" {
			return "x'" + hex.EncodeToString(b) + "'"
		}
		return `'\x` + hex.EncodeToString(b) + `'::bytea`
	case genBits:
		n := c.CharLen
		if n <= 0 {
			n = c.NumPrecision // MySQL reports BIT(n) as precision n
		}
		if n <= 0 {
			n = 8
		}
		if strings.EqualFold(c.UDT, "varbit") {
			n = 1 + r.Intn(n)
		}
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteByte(byte('0' + r.Intn(2)))
		}
		if ctx.engine == "mysql" {
			return "b'" + b.String() + "'"
		}
		return "B'" + b.String() + "'"
	case genGeoPoint:
		return geoLit(ctx, c)
	case genRange:
		return rangeLit(ctx, c)
	case genArrayOf:
		return g.arrayLit(ctx)
	default:
		return clip(q(pick(r, words)), c)
	}
}

// timeLit formats a time for the column's kind.
func (g colGen) timeLit(ctx *genCtx, t time.Time) string {
	if colKind(g.col) == kDate {
		return ctx.lit(t.UTC().Format("2006-01-02"))
	}
	return ctx.lit(fmtTS(g.col, t, ctx.rng))
}

// decRange is the min and max for a decimal generator: options, else a CHECK, else defaults.
func (g colGen) decRange(dlo, dhi float64) (float64, float64) {
	lo, hi := dlo, dhi
	if c := g.col.Check; c != nil {
		if c.Min != nil {
			lo = *c.Min
		}
		if c.Max != nil {
			hi = *c.Max
		}
		if lo > hi {
			hi = lo + dhi
		}
	}
	lo, hi = g.optF("min", lo), g.optF("max", hi)
	if m := decCap(g.col); hi > m {
		hi = m
	}
	if lo > hi {
		lo = hi
	}
	return lo, hi
}

// fmtDec formats a decimal value at the column's scale.
func (g colGen) fmtDec(v float64) string {
	scale := g.col.NumScale
	if scale == 0 && g.col.NumPrecision == 0 {
		scale = 2
		switch strings.ToLower(g.col.UDT) {
		case "float4", "float8", "real", "float", "double", "double precision":
			scale = 4
		}
	}
	if colKind(g.col) == kInt {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return strconv.FormatFloat(v, 'f', scale, 64)
}

// listOpt reads a list option: a JSON array, or a comma-separated string.
func (g colGen) listOpt(k string) []string {
	v, ok := g.opts[k]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, fmt.Sprint(e))
		}
		return out
	case []string:
		return x
	case string:
		var out []string
		for _, p := range strings.Split(x, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

// weightedOpt reads "values" as "a:3, b:1" (or a list with even weights).
func (g colGen) weightedOpt() ([]string, []float64) {
	var vals []string
	var wts []float64
	for _, p := range g.listOpt("values") {
		v, w, found := strings.Cut(p, ":")
		f := 1.0
		if found {
			if x, err := strconv.ParseFloat(strings.TrimSpace(w), 64); err == nil && x >= 0 {
				f = x
			} else {
				v = p
			}
		}
		vals = append(vals, strings.TrimSpace(v))
		wts = append(wts, f)
	}
	return vals, wts
}

// typedLit renders a chosen value for the column's kind (number, boolean or string).
func (g colGen) typedLit(ctx *genCtx, v string) string {
	switch colKind(g.col) {
	case kInt, kFloat:
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return v
		}
	case kBool:
		if b, err := strconv.ParseBool(v); err == nil {
			if ctx.engine == "mysql" {
				if b {
					return "1"
				}
				return "0"
			}
			return strconv.FormatBool(b)
		}
	}
	return clip(ctx.lit(v), g.col)
}

func weightedPick(r *rand.Rand, w []float64) int {
	var sum float64
	for _, x := range w {
		sum += x
	}
	if sum <= 0 {
		return r.Intn(len(w))
	}
	u := r.Float64() * sum
	for i, x := range w {
		if u < x {
			return i
		}
		u -= x
	}
	return len(w) - 1
}

// zipfWeights is a long-tail weighting for n values: 1, 1/2, 1/3, …
func zipfWeights(n int) []float64 {
	w := make([]float64, n)
	for i := range w {
		w[i] = 1 / float64(i+1)
	}
	return w
}

// fittingStatuses is the status words that fit the column's length.
func fittingStatuses(c dgColumn) []string {
	if c.CharLen <= 0 {
		return statuses
	}
	var out []string
	for _, s := range statuses {
		if len(s) <= c.CharLen {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"A", "B", "C"}
	}
	return out
}

// constantLit renders a constant for the column's type. Validation (validateColGen) has
// already refused one that does not parse.
func constantLit(engine string, c dgColumn, v string) string {
	switch colKind(c) {
	case kInt, kFloat, kYear:
		if v == "" {
			return "0"
		}
		return v
	case kBool:
		b, _ := strconv.ParseBool(v)
		if engine == "mysql" {
			if b {
				return "1"
			}
			return "0"
		}
		return strconv.FormatBool(b)
	}
	return sqlLitFor(engine, v)
}

// ------------------------------------------------------------- literals for special types

func geoLit(ctx *genCtx, c dgColumn) string {
	r := ctx.rng
	l := ctx.getLoc()
	lat := l.Lat + (r.Float64()-0.5)*0.2
	lon := l.Lon + (r.Float64()-0.5)*0.2
	if ctx.engine != "mysql" {
		// PostgreSQL's built-in point is (x, y).
		return ctx.lit(fmt.Sprintf("(%.6f,%.6f)", lon, lat))
	}
	xy := func(la, lo float64) string {
		if c.SRID == 4326 {
			return fmt.Sprintf("%.6f %.6f", la, lo) // MySQL's geographic SRS is latitude first
		}
		return fmt.Sprintf("%.6f %.6f", lo, la)
	}
	var wkt string
	switch strings.ToLower(c.UDT) {
	case "linestring":
		wkt = fmt.Sprintf("LINESTRING(%s, %s)", xy(lat, lon), xy(lat+0.01, lon+0.01))
	case "polygon":
		d := 0.01
		wkt = fmt.Sprintf("POLYGON((%s, %s, %s, %s, %s))", xy(lat, lon), xy(lat, lon+d), xy(lat+d, lon+d), xy(lat+d, lon), xy(lat, lon))
	case "multipoint":
		wkt = fmt.Sprintf("MULTIPOINT((%s), (%s))", xy(lat, lon), xy(lat+0.01, lon))
	default:
		wkt = fmt.Sprintf("POINT(%s)", xy(lat, lon))
	}
	return fmt.Sprintf("ST_GeomFromText('%s', %d)", wkt, c.SRID)
}

func rangeLit(ctx *genCtx, c dgColumn) string {
	r := ctx.rng
	switch strings.ToLower(c.UDT) {
	case "int4range", "int8range":
		lo := r.Intn(10000)
		return ctx.lit(fmt.Sprintf("[%d,%d)", lo, lo+1+r.Intn(500)))
	case "numrange":
		lo := r.Float64() * 1000
		return ctx.lit(fmt.Sprintf("[%.2f,%.2f)", lo, lo+r.Float64()*100+0.01))
	case "daterange":
		from, to := ctx.window()
		a := randBetween(r, from, to)
		return ctx.lit(fmt.Sprintf("[%s,%s)", a.Format("2006-01-02"), a.AddDate(0, 0, 1+r.Intn(30)).Format("2006-01-02")))
	default: // tsrange, tstzrange
		from, to := ctx.window()
		a := randBetween(r, from, to)
		b := a.Add(time.Duration(1+r.Intn(72*60)) * time.Minute)
		return ctx.lit(fmt.Sprintf(`["%s","%s")`, a.Format("2006-01-02 15:04:05"), b.Format("2006-01-02 15:04:05")))
	}
}

// arrayLit is ARRAY[…]::type[] with elements from the element's own generator.
func (g colGen) arrayLit(ctx *genCtx) string {
	elemType := strings.TrimSuffix(g.col.DataType, "[]")
	lo, hi := int(g.optF("minLen", 1)), int(g.optF("maxLen", 4))
	if hi < lo {
		hi = lo
	}
	n := lo + ctx.rng.Intn(hi-lo+1)
	if n == 0 || g.elem == nil {
		return "'{}'::" + elemType + "[]"
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = g.elem.valueRaw(ctx)
	}
	return "ARRAY[" + strings.Join(parts, ",") + "]::" + elemType + "[]"
}

// elemColumn is the column an array's elements are generated as.
func elemColumn(c dgColumn) dgColumn {
	return dgColumn{Name: c.Name, UDT: strings.TrimPrefix(c.UDT, "_"), DataType: strings.TrimSuffix(c.DataType, "[]")}
}

// fkValue picks this row's value for an FK column: one tuple per constraint per row, so the
// columns of a composite key always come from the same parent row.
func (ctx *genCtx) fkValue(c dgColumn) string {
	fk := c.FK
	tuples := ctx.fk[fk.Constraint]
	if len(tuples) == 0 {
		return "NULL"
	}
	if ctx.fkPick == nil {
		ctx.fkPick = map[string]int{}
	}
	idx, ok := ctx.fkPick[fk.Constraint]
	if !ok {
		if pr, isPerm := ctx.permGroups[fk.Constraint]; isPerm {
			idx = ctx.permIndex(pr)
		} else if d := ctx.fkDist[fk.Constraint]; d != nil {
			idx = d.pick(ctx.rng, ctx.row, len(tuples))
		} else {
			idx = ctx.rng.Intn(len(tuples))
		}
		ctx.fkPick[fk.Constraint] = idx
	}
	if fk.Index >= len(tuples[idx]) {
		return "NULL"
	}
	return tuples[idx][fk.Index]
}

// permIndex is the row's position in a composite-unique key's combinations: a bijection of
// the row index onto [0, N), decoded into one index per member constraint, so no two rows
// of the job share a combination.
func (ctx *genCtx) permIndex(pr permRef) int {
	if ctx.tuplePk == nil {
		ctx.tuplePk = map[string]int{}
	}
	sizes := ctx.permSizes[pr.group]
	total := int64(1)
	for _, s := range sizes {
		total *= int64(max(s, 1))
	}
	var p int64
	if free := ctx.permFree[pr.group]; len(free) > 0 {
		p = free[permute(ctx.row%int64(len(free)), int64(len(free)))]
	} else {
		p = permute(ctx.row, total)
	}
	for i := 0; i < pr.pos; i++ {
		p /= int64(max(sizes[i], 1))
	}
	return int(p % int64(max(sizes[pr.pos], 1)))
}

// permute maps i in [0,n) to a distinct position in [0,n).
func permute(i, n int64) int64 {
	if n <= 1 {
		return 0
	}
	primes := []int64{1_000_003, 999_983, 7_919, 104_729}
	p := primes[0]
	for _, x := range primes {
		if n%x != 0 {
			p = x
			break
		}
	}
	return (i%n*(p%n) + n/3) % n
}

// ------------------------------------------------------------- helpers

func minI(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxI(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func pick(r *rand.Rand, s []string) string { return s[r.Intn(len(s))] }

// randDate is a time in the five years before now (MongoDB and the old callers).
func randDate(r *rand.Rand) time.Time {
	now := time.Now().UTC()
	return randBetween(r, now.AddDate(-5, 0, 0), now)
}

func randUUID(r *rand.Rand) string {
	b := make([]byte, 16)
	r.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// uuid7 is a time-ordered UUID (RFC 9562 version 7).
func uuid7(r *rand.Rand, t time.Time) string {
	b := make([]byte, 16)
	r.Read(b)
	ms := uint64(t.UnixMilli())
	for i := 0; i < 6; i++ {
		b[i] = byte(ms >> (40 - 8*i))
	}
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func ulid(r *rand.Rand, t time.Time) string {
	ms := uint64(t.UnixMilli())
	out := make([]byte, 26)
	for i := 9; i >= 0; i-- {
		out[i] = crockford[ms&31]
		ms >>= 5
	}
	for i := 10; i < 26; i++ {
		out[i] = crockford[r.Intn(32)]
	}
	return string(out)
}

func randHexStr(r *rand.Rand, n int) string {
	b := make([]byte, (n+1)/2)
	r.Read(b)
	return hex.EncodeToString(b)[:n]
}

func randBase64ish(r *rand.Rand, n int) string {
	const a = "./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = a[r.Intn(len(a))]
	}
	return string(b)
}

func ean13(r *rand.Rand) string {
	d := make([]int, 12)
	for i := range d {
		d[i] = r.Intn(10)
	}
	d[0] = 2 // the 2xx prefixes are for internal use: never a real product
	sum := 0
	for i, x := range d {
		if i%2 == 1 {
			sum += 3 * x
		} else {
			sum += x
		}
	}
	var b strings.Builder
	for _, x := range d {
		b.WriteByte(byte('0' + x))
	}
	b.WriteByte(byte('0' + (10-sum%10)%10))
	return b.String()
}

func isbn13(r *rand.Rand) string {
	d := []int{9, 7, 9}
	for len(d) < 12 {
		d = append(d, r.Intn(10))
	}
	sum := 0
	for i, x := range d {
		if i%2 == 1 {
			sum += 3 * x
		} else {
			sum += x
		}
	}
	var b strings.Builder
	for _, x := range d {
		b.WriteByte(byte('0' + x))
	}
	b.WriteByte(byte('0' + (10-sum%10)%10))
	return b.String()
}

var reNonSlug = mustRe(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(asciiFold(s))
	return strings.Trim(reNonSlug.ReplaceAllString(s, "-"), "-")
}

// asciiFold drops accents from the letters the name lists use.
func asciiFold(s string) string {
	r := strings.NewReplacer("á", "a", "à", "a", "ä", "a", "â", "a", "ã", "a", "é", "e", "è", "e", "ë", "e", "ê", "e",
		"í", "i", "ï", "i", "ó", "o", "ö", "o", "ô", "o", "õ", "o", "ú", "u", "ü", "u", "ñ", "n", "ç", "c", "ß", "ss", "'", "")
	return r.Replace(s)
}

// emailFor is first.last + digits at a made-up domain.
func emailFor(r *rand.Rand, first, last string) string {
	local := strings.ReplaceAll(slugify(first), "-", "") + "." + strings.ReplaceAll(slugify(last), "-", "")
	return local + strconv.Itoa(r.Intn(1000)) + "@" + sampleDomain(r)
}

// phoneFor is a phone number in the country's format, with its dialling code.
func phoneFor(r *rand.Rand, c *countryRec) string {
	if c == nil {
		return fmt.Sprintf("+1 %03d %03d %04d", 200+r.Intn(800), 200+r.Intn(800), r.Intn(10000))
	}
	return "+" + c.Dial + " " + patternString(r, c.Phone)
}

func lorem(r *rand.Rand, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = pick(r, words)
	}
	return strings.Join(w, " ")
}

// mixSeed combines a job seed with a batch's first row, so a batch's values depend only on
// the seed and where the batch starts, not on which worker took it.
func mixSeed(seed, row int64) int64 {
	h := md5.Sum([]byte(strconv.FormatInt(seed, 10) + ":" + strconv.FormatInt(row, 10)))
	var v int64
	for i := 0; i < 8; i++ {
		v = v<<8 | int64(h[i])
	}
	return v
}

// ------------------------------------------------------------ computed columns (F5)

// colExpr is an expr or copy column: its expression, and the column index of each name in it.
type colExpr struct {
	idx  int
	e    scnExpr
	refs map[string]int
}

// planColExprs parses the expr and copy columns and orders them so that one may use another
// that comes before it in the evaluation, wherever it sits in the table.
func planColExprs(gens []colGen) ([]colExpr, error) {
	byName := map[string]int{}
	for i, g := range gens {
		byName[g.col.Name] = i
	}
	pending := map[int]colExpr{}
	for i, g := range gens {
		var e scnExpr
		switch g.gen {
		case genExpr:
			src := strings.TrimSpace(g.optS("expr", ""))
			if src == "" {
				return nil, fmt.Errorf("%s: write the expression, e.g. quantity * price", g.col.Name)
			}
			var err error
			if e, err = parseScnExpr(src); err != nil {
				return nil, fmt.Errorf("%s: %v", g.col.Name, err)
			}
		case genCopy:
			from := strings.TrimSpace(g.optS("from", ""))
			if from == "" {
				return nil, fmt.Errorf("%s: choose the column to copy", g.col.Name)
			}
			e = exprName(from)
		default:
			continue
		}
		x := colExpr{idx: i, e: e, refs: map[string]int{}}
		for _, n := range e.names() {
			j, ok := byName[n]
			switch {
			case !ok:
				return nil, fmt.Errorf("%s: no column %s among the generated ones (not in the table, or skipped or left to the database)", g.col.Name, n)
			case j == i:
				return nil, fmt.Errorf("%s: the expression uses the column itself", g.col.Name)
			case gens[j].gen == genSkip || gens[j].gen == genDefault:
				return nil, fmt.Errorf("%s: %s is not generated (skipped or left to the database), so it has no value to use", g.col.Name, n)
			}
			x.refs[n] = j
		}
		pending[i] = x
	}
	var out []colExpr
	for len(pending) > 0 {
		var ready []int
		for i, x := range pending {
			ok := true
			for _, j := range x.refs {
				if _, wait := pending[j]; wait {
					ok = false
				}
			}
			if ok {
				ready = append(ready, i)
			}
		}
		if len(ready) == 0 {
			var names []string
			for i := range pending {
				names = append(names, gens[i].col.Name)
			}
			sort.Strings(names)
			return nil, fmt.Errorf("the expressions of %s use each other in a circle", strings.Join(names, ", "))
		}
		sort.Ints(ready)
		for _, i := range ready {
			out = append(out, pending[i])
			delete(pending, i)
		}
	}
	return out, nil
}

// evalColExprs fills the computed columns of a row whose other literals are in out. A value
// that cannot be computed (a NULL operand, a division by zero) is NULL; the first error is
// returned, so a plan can be checked on a trial row.
func evalColExprs(gc *genCtx, gens []colGen, exprs []colExpr, out []string) error {
	if len(exprs) == 0 {
		return nil
	}
	sg := &scnGen{r: &randSrc{gc.rng}, asOf: gc.nowT()}
	var first error
	for _, x := range exprs {
		get := func(n string) any {
			j, ok := x.refs[n]
			if !ok {
				return nil
			}
			return unLit(gens[j].col, out[j], gc.engine)
		}
		v, err := x.e.eval(get, sg)
		if err != nil {
			if first == nil {
				first = fmt.Errorf("%s: %v", gens[x.idx].col.Name, err)
			}
			out[x.idx] = "NULL"
			continue
		}
		out[x.idx] = exprLit(gc, gens[x.idx].col, v)
	}
	return first
}

// unLit reads a generated literal back as a value: a number, a time, a boolean or a string
// (nil for NULL).
func unLit(c dgColumn, lit, engine string) any {
	s := strings.TrimSpace(lit)
	if s == "" || strings.EqualFold(s, "NULL") {
		return nil
	}
	if i := strings.LastIndex(s, "::"); i > 0 && strings.HasSuffix(s[:i], "'") {
		s = s[:i] // 'x'::jsonb
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		body := strings.ReplaceAll(s[1:len(s)-1], "''", "'")
		if engine == "mysql" {
			body = strings.ReplaceAll(body, `\\`, `\`)
		}
		switch colKind(c) {
		case kDate, kTimestamp:
			for _, layout := range []string{"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999", "2006-01-02"} {
				if t, err := time.Parse(layout, body); err == nil {
					return t.UTC()
				}
			}
		case kInt, kFloat, kYear:
			if f, err := strconv.ParseFloat(body, 64); err == nil {
				return f
			}
		}
		return body
	}
	switch strings.ToUpper(s) {
	case "TRUE":
		return true
	case "FALSE":
		return false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if colKind(c) == kBool {
			return f != 0
		}
		return f
	}
	return s
}

// exprLit writes a computed value as a literal for the column.
func exprLit(gc *genCtx, c dgColumn, v any) string {
	k := colKind(c)
	num := func(f float64) string {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "NULL"
		}
		switch {
		case k == kInt || k == kYear:
			return strconv.FormatInt(int64(math.Round(f)), 10)
		case c.NumScale > 0:
			return strconv.FormatFloat(f, 'f', c.NumScale, 64)
		case strings.Contains(strings.ToLower(c.DataType), "dec") || strings.Contains(strings.ToLower(c.DataType), "numeric"):
			return strconv.FormatFloat(math.Round(f), 'f', 0, 64) // DECIMAL(p,0)
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	switch x := v.(type) {
	case nil:
		return "NULL"
	case float64:
		switch k {
		case kInt, kYear, kFloat:
			return num(x)
		case kBool:
			return boolLit(x != 0)
		}
		return clip(gc.lit(strconv.FormatFloat(x, 'f', -1, 64)), c)
	case time.Time:
		switch k {
		case kDate:
			return gc.lit(x.UTC().Format("2006-01-02"))
		case kTimestamp:
			s := x.UTC().Format("2006-01-02 15:04:05")
			if n := fracDigits(c); n > 0 {
				s += x.UTC().Format(".000000")[:n+1]
			}
			if strings.EqualFold(c.UDT, "timestamptz") {
				s += "+00"
			}
			return gc.lit(s)
		case kInt:
			return strconv.FormatInt(x.Unix(), 10)
		}
		return clip(gc.lit(x.UTC().Format("2006-01-02 15:04:05")), c)
	case time.Duration:
		switch k {
		case kInt, kFloat:
			return num(x.Seconds())
		case kInterval:
			return gc.lit(fmt.Sprintf("%d seconds", int64(x.Seconds())))
		}
		return clip(gc.lit(x.String()), c)
	case bool:
		switch k {
		case kInt:
			if x {
				return "1"
			}
			return "0"
		case kBool:
			return boolLit(x)
		}
		return clip(gc.lit(strconv.FormatBool(x)), c)
	case string:
		if k == kInt || k == kFloat || k == kYear {
			if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
				return num(f)
			}
		}
		return clip(gc.lit(x), c)
	}
	return clip(gc.lit(fmt.Sprint(v)), c)
}

func boolLit(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}

// ------------------------------------------------------------ FK distribution (F5)

// fkDist spreads a foreign key's rows over its parents: a long tail (zipf), exactly N rows per
// parent, or a count per parent drawn between two bounds (0 to N).
type fkDist struct {
	kind   string    // zipf | exactly | perParent
	cum    []float64 // zipf: cumulative weights
	per    int64     // exactly: rows per parent
	prefix []int64   // perParent: the rows before each parent
	cap    int64     // exactly, perParent: the rows the parents can take
}

// fkDistKind is the column's distribution option ("" for even).
func fkDistKind(g colGen) (string, error) {
	switch k := g.optS("dist", ""); k {
	case "", "uniform":
		return "", nil
	case "zipf", "exactly", "perParent":
		return k, nil
	default:
		return "", fmt.Errorf("%s: dist %q is not uniform, zipf, exactly or perParent", g.col.Name, k)
	}
}

// fkDistParents is how many parent keys to read for the distribution: for exactly N, as
// many as the rows need; for a count per parent, every parent (up to max); else the sample.
func fkDistParents(g colGen, sample int, rows int64, max int) int {
	k, _ := fkDistKind(g)
	switch k {
	case "exactly":
		per := int64(g.optF("per", 1))
		if per < 1 {
			per = 1
		}
		return int(minI((rows+per-1)/per, int64(max)))
	case "perParent":
		return max
	}
	return sample
}

// newFKDist builds the distribution over n sampled parents for a job of rows rows.
func newFKDist(g colGen, n int, rows, seed int64) (*fkDist, error) {
	k, err := fkDistKind(g)
	if err != nil || k == "" {
		return nil, err
	}
	if n == 0 {
		return nil, nil // no parents: the column is NULL, and the plan says why
	}
	d := &fkDist{kind: k}
	switch k {
	case "zipf":
		w := zipfWeights(n)
		d.cum = make([]float64, n)
		var t float64
		for i, x := range w {
			t += x
			d.cum[i] = t
		}
	case "exactly":
		d.per = int64(g.optF("per", 1))
		if d.per < 1 {
			return nil, fmt.Errorf("%s: exactly needs at least 1 row per parent", g.col.Name)
		}
		d.cap = d.per * int64(n)
	case "perParent":
		lo, hi := int64(g.optF("perMin", 0)), int64(g.optF("perMax", 3))
		if lo < 0 || hi < lo || hi < 1 {
			return nil, fmt.Errorf("%s: rows per parent must run from a minimum of 0 or more to a maximum of 1 or more", g.col.Name)
		}
		r := rand.New(rand.NewSource(mixSeed(seed, -7)))
		d.prefix = make([]int64, n+1)
		for i := 0; i < n; i++ {
			d.prefix[i+1] = d.prefix[i] + lo + r.Int63n(hi-lo+1)
		}
		d.cap = d.prefix[n]
	}
	if d.cap > 0 && rows > d.cap {
		return nil, fmt.Errorf("%s: %s parents take at most %s rows this way, not %s", g.col.Name, fmtInt(int64(n)), fmtInt(d.cap), fmtInt(rows))
	}
	if (k == "exactly" || k == "perParent") && d.cap == 0 {
		return nil, fmt.Errorf("%s: the parents take no rows this way (every count came out 0)", g.col.Name)
	}
	return d, nil
}

// pick is the parent index for a row.
func (d *fkDist) pick(r *rand.Rand, row int64, n int) int {
	switch d.kind {
	case "zipf":
		u := r.Float64() * d.cum[len(d.cum)-1]
		return min(sort.SearchFloat64s(d.cum, u), n-1)
	case "exactly":
		return min(int(row%d.cap/d.per), n-1)
	case "perParent":
		// A bijection of the rows onto the slots, so when the rows are fewer than the slots
		// every parent still keeps within its count.
		slot := permute(row%d.cap, d.cap)
		return min(sort.Search(len(d.prefix)-1, func(i int) bool { return d.prefix[i+1] > slot }), n-1)
	}
	return r.Intn(n)
}

// ------------------------------------------------------------ self-reference trees (F5)

// treeParents links n rows into a tree: the first roots rows are roots (parent -1) and each
// later row takes a random earlier row as its parent, among those above the last of depth
// levels and with fewer than fanOut children (0: no limit). A row that finds no such parent,
// because every level is full, starts a new root, so the limits always hold.
func treeParents(n, roots, depth, fanOut int, r *rand.Rand) []int {
	parent := make([]int, n)
	level := make([]int, n)
	kids := make([]int, n)
	var open []int // rows that can still take a child
	pos := make([]int, n)
	add := func(i int) {
		if depth > 0 && level[i] >= depth-1 {
			return
		}
		pos[i] = len(open)
		open = append(open, i)
	}
	drop := func(i int) {
		k := pos[i]
		last := open[len(open)-1]
		open[k], pos[last] = last, k
		open = open[:len(open)-1]
	}
	for i := 0; i < n; i++ {
		if i < max(roots, 1) || len(open) == 0 {
			parent[i] = -1
			add(i)
			continue
		}
		p := open[r.Intn(len(open))]
		parent[i], level[i] = p, level[p]+1
		kids[p]++
		if fanOut > 0 && kids[p] >= fanOut {
			drop(p)
		}
		add(i)
	}
	return parent
}
