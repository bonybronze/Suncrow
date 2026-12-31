package db

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestCollectionTLSParsesHttpxCertificate(t *testing.T) {
	raw := json.RawMessage(`{
		"host":"example.com","port":"443","tls_version":"tls13",
		"not_before":"2026-11-24T23:48:34Z","not_after":"2027-02-22T23:53:08Z",
		"subject_dn":"CN=example.com","subject_cn":"example.com",
		"subject_an":["example.com","*.example.com"],
		"serial":"77:28:85","issuer_dn":"CN=Example CA","issuer_cn":"Example CA",
		"fingerprint_hash":{"sha256":"56986996436e5efd8e9355479c92c97ac3a5c1d25699783239674cb44d0c5220"}
	}`)
	tlsMap, certs := collectionTLS(raw)
	if len(tlsMap) == 0 {
		t.Fatal("tls map should keep parsed metadata")
	}
	if len(certs) != 1 {
		t.Fatalf("certs = %d, want 1", len(certs))
	}
	cert := certs[0]
	wantExpiry := time.Date(2027, 2, 22, 23, 53, 8, 0, time.UTC)
	if !cert.NotAfter.Equal(wantExpiry) {
		t.Fatalf("not_after = %s, want %s", cert.NotAfter, wantExpiry)
	}
	if cert.FingerprintSHA256 != "56986996436e5efd8e9355479c92c97ac3a5c1d25699783239674cb44d0c5220" {
		t.Fatalf("fingerprint = %q", cert.FingerprintSHA256)
	}
	if !slices.Contains(cert.SANs, "*.example.com") {
		t.Fatalf("sans = %v, want subject_an values", cert.SANs)
	}
}
