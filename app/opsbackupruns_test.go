package main

import "testing"

// xbcloud has no endpoint when the storage refused the keys, and then looks for a host that is not there:
// the refusal is the cause.
func TestOpsBackupAnswerBeforeHost(t *testing.T) {
	log := "+ aws s3 ls\naws: [ERROR]: An error occurred (SignatureDoesNotMatch) when calling the ListObjectsV2 operation\n+ log INFO\nerror: http request failed: Couldn't resolve host name\n261223 22:33:38 xbcloud: Probe failed. Please check your credentials and endpoint settings.\n"
	if n, l := opsLogWhy([]byte(log), ""); n != 2 {
		t.Errorf("line %d: %s", n, l)
	}
	if n, l := opsLogWhy([]byte("error: http request failed: Couldn't resolve host name\nxbcloud: failed\n"), ""); n != 1 {
		t.Errorf("line %d: %s", n, l)
	}
}
