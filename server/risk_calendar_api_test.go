package server

import (
	"strconv"
	"testing"
)

func TestRiskCalendarLocationDefaultsToUTCAndHonorsConfiguration(t *testing.T) {
	t.Setenv("SUNCROW_RISK_TIMEZONE", "")
	loc, err := riskCalendarLocation()
	if err != nil || loc.String() != "UTC" {
		t.Fatalf("default location = %v, err %v", loc, err)
	}

	t.Setenv("SUNCROW_RISK_TIMEZONE", "Asia/Shanghai")
	loc, err = riskCalendarLocation()
	if err != nil || loc.String() != "Asia/Shanghai" {
		t.Fatalf("configured location = %v, err %v", loc, err)
	}

	t.Setenv("SUNCROW_RISK_TIMEZONE", "not/a-timezone")
	if _, err := riskCalendarLocation(); err == nil {
		t.Fatal("invalid timezone must be rejected")
	}
}

func TestRiskCalendarPageParameters(t *testing.T) {
	if got, err := riskCalendarPageParam("", 40); err != nil || got != 40 {
		t.Fatalf("default page size = %d, err %v", got, err)
	}
	if got, err := riskCalendarPageParam("100", 40); err != nil || got != 100 {
		t.Fatalf("max page size = %d, err %v", got, err)
	}
	for _, raw := range []string{"0", "101", "nope"} {
		if _, err := riskCalendarPageParam(raw, 40); err == nil {
			t.Fatalf("invalid page size %q was accepted", raw)
		}
	}
	if got, err := riskCalendarOffsetParam("20"); err != nil || got != 20 {
		t.Fatalf("offset = %d, err %v", got, err)
	}
	for _, raw := range []string{"-1", "nope"} {
		if _, err := riskCalendarOffsetParam(raw); err == nil {
			t.Fatalf("invalid offset %q was accepted", raw)
		}
	}
}

func TestRiskCalendarIndustryParameters(t *testing.T) {
	for _, raw := range []string{"", "0", "false"} {
		if got, err := riskCalendarBoolParam(raw); err != nil || got {
			t.Fatalf("bool %q = %v, err %v, want false", raw, got, err)
		}
	}
	for _, raw := range []string{"1", "true", "TRUE"} {
		if got, err := riskCalendarBoolParam(raw); err != nil || !got {
			t.Fatalf("bool %q = %v, err %v, want true", raw, got, err)
		}
	}
	for _, raw := range []string{"yes", "2"} {
		if _, err := riskCalendarBoolParam(raw); err == nil {
			t.Fatalf("invalid bool %q was accepted", raw)
		}
	}
	if got, err := riskCalendarIndustryDaysParam(""); err != nil || got != 90 {
		t.Fatalf("default industry window = %d, err %v, want 90", got, err)
	}
	for _, want := range []int{0, 30, 90, 180} {
		if got, err := riskCalendarIndustryDaysParam(strconv.Itoa(want)); err != nil || got != want {
			t.Fatalf("industry window %d = %d, err %v", want, got, err)
		}
	}
	for _, raw := range []string{"-1", "7", "365", "nope"} {
		if _, err := riskCalendarIndustryDaysParam(raw); err == nil {
			t.Fatalf("invalid industry window %q was accepted", raw)
		}
	}
	if got, err := riskLeadLimitParam(""); err != nil || got != 50 {
		t.Fatalf("default lead limit = %d, err %v", got, err)
	}
	if got, err := riskLeadLimitParam("200"); err != nil || got != 200 {
		t.Fatalf("max lead limit = %d, err %v", got, err)
	}
	for _, raw := range []string{"0", "201", "nope"} {
		if _, err := riskLeadLimitParam(raw); err == nil {
			t.Fatalf("invalid lead limit %q was accepted", raw)
		}
	}
}
