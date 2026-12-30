package db

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LCUstiEcho/suncrow/scan/ingest"
)

func TestExternalIngestItemFromScanEndpointFields(t *testing.T) {
	status := 403
	length := int64(512)
	item, err := externalIngestItemFromScan(ingest.Asset{
		Type: "endpoint", URL: "https://app.example.com/admin", Method: "GET",
		StatusCode: &status, ContentLength: &length, PageTitle: "Admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.Kind != "endpoint" || item.Identifiers["method"] != "GET" ||
		item.Fields["status_code"] != status || item.Fields["content_length"] != length ||
		item.Fields["page_title"] != "Admin" {
		t.Fatalf("mapped endpoint item = %+v", item)
	}
}

func TestUpsertObservationAssetPersistsEndpointHTTPFields(t *testing.T) {
	d, assets, _ := testSetup(t)
	defer d.Close()

	host := fmt.Sprintf("obs-ep-%d.example.com", time.Now().UnixNano())
	rawURL := "https://" + host + "/admin"
	status := 403
	length := int64(512)
	id, err := upsertObservationAsset(assets, 0, &ingest.Asset{
		Type: "endpoint", URL: rawURL, Method: "unknown",
		StatusCode: &status, ContentLength: &length,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE url LIKE $1 OR domain = $2`, "%"+host+"%", host)

	var assetType, method string
	var gotStatus *int
	var gotLength *int64
	if err := d.QueryRow(`SELECT type, method, status_code, content_length FROM assets WHERE id = $1`, id).
		Scan(&assetType, &method, &gotStatus, &gotLength); err != nil {
		t.Fatal(err)
	}
	if assetType != "endpoint" || method != "UNKNOWN" ||
		gotStatus == nil || *gotStatus != status ||
		gotLength == nil || *gotLength != length {
		t.Fatalf("endpoint asset = type %q method %q status %v length %v", assetType, method, gotStatus, gotLength)
	}
}

func TestObservationHostMetadataPersistsToIPAsset(t *testing.T) {
	d, assets, _ := testSetup(t)
	defer d.Close()

	ip := ""
	for last := 1; last <= 254; last++ {
		candidate := fmt.Sprintf("203.0.113.%d", last)
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM assets WHERE type='ip' AND ip=$1)`, candidate).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			ip = candidate
			break
		}
	}
	if ip == "" {
		t.Skip("no free TEST-NET-3 address")
	}
	asset := &ingest.Asset{
		Type: "ip", IP: ip,
		OperatingSystem: "Windows Server 2019 Standard",
		MACAddresses:    []string{"aa:bb:cc:dd:ee:ff"},
		Workgroup:       "LAB",
		ADDomain:        "northstar.test",
		JoinState:       "ad_domain",
	}
	id, err := upsertObservationAsset(assets, 0, asset)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, id)

	if err := assets.UpdateAssetEnrichment(id, AssetEnrichment{Metadata: observationHostMetadata(asset)}); err != nil {
		t.Fatal(err)
	}
	var osName, workgroup, adDomain, joinState, macs string
	if err := d.QueryRow(`
SELECT COALESCE(extra->>'os',''), COALESCE(extra->>'workgroup',''),
       COALESCE(extra->>'ad_domain',''), COALESCE(extra->>'join_state',''),
       COALESCE(extra->>'mac_addresses','')
FROM assets WHERE id = $1`, id).Scan(&osName, &workgroup, &adDomain, &joinState, &macs); err != nil {
		t.Fatal(err)
	}
	if osName != asset.OperatingSystem || workgroup != asset.Workgroup ||
		adDomain != asset.ADDomain || joinState != asset.JoinState ||
		!strings.Contains(macs, "aa:bb:cc:dd:ee:ff") {
		t.Fatalf("host metadata = os %q workgroup %q ad %q join %q macs %q",
			osName, workgroup, adDomain, joinState, macs)
	}
}
