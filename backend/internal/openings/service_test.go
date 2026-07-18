package openings

import (
	"bytes"
	"testing"
	"time"
)

func TestRequestDigestBindsEveryRequestField(t *testing.T) {
	base := requestDigest(
		"11111111-1111-4111-8111-111111111111",
		"44444444-4444-4444-8444-222222222222",
		"deu1",
	)
	cases := [][]byte{
		requestDigest("11111111-1111-4111-8111-333333333333", "44444444-4444-4444-8444-222222222222", "deu1"),
		requestDigest("11111111-1111-4111-8111-111111111111", "44444444-4444-4444-8444-333333333333", "deu1"),
		requestDigest("11111111-1111-4111-8111-111111111111", "44444444-4444-4444-8444-222222222222", "usa1"),
	}
	for _, digest := range cases {
		if bytes.Equal(base, digest) {
			t.Fatal("different application request produced the same digest")
		}
	}
}

func TestValidApplicationBatch(t *testing.T) {
	const (
		userID = "11111111-1111-4111-8111-111111111111"
		cellID = "ind1"
		first  = "66666666-6666-4666-8666-111111111111"
		second = "66666666-6666-4666-8666-222222222222"
	)
	applications := []Application{
		{ApplicationID: second, HubUserID: userID, HubCellID: cellID, CreatedAt: time.Now()},
		{ApplicationID: first, HubUserID: userID, HubCellID: cellID, CreatedAt: time.Now()},
	}
	if !validApplicationBatch(applications, []string{first, second}, userID, cellID) {
		t.Fatal("valid out-of-order response was rejected")
	}
	applications[0].ApplicationID = first
	if validApplicationBatch(applications, []string{first, second}, userID, cellID) {
		t.Fatal("duplicate response ID was accepted")
	}
	applications[0].ApplicationID = second
	applications[0].HubUserID = "11111111-1111-4111-8111-333333333333"
	if validApplicationBatch(applications, []string{first, second}, userID, cellID) {
		t.Fatal("response for another user was accepted")
	}
}

func TestValidCellID(t *testing.T) {
	for _, value := range []string{"ind1", "eu-west-1", "a"} {
		if !validCellID(value) {
			t.Fatalf("valid cell ID %q was rejected", value)
		}
	}
	for _, value := range []string{"", "IND1", "-ind1", "ind1/mesh"} {
		if validCellID(value) {
			t.Fatalf("invalid cell ID %q was accepted", value)
		}
	}
}
