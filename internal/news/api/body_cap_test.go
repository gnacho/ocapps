package api

import (
	"strings"
	"testing"
)

// TestOversizedBodyIsRefusedAs422 pins what this module answers to a body over
// the cap, and says why #152 did not change it.
//
// The audit behind #152 found four decode paths. Two had NO cap and were the
// defect (notes and photos: one authenticated request could ask the decoder
// for four times the body it sent, on a 2 GB container). This module was never
// one of them - httpx.DecodeBody caps it at 4 MB, so there is nothing here to
// exploit.
//
// What is left is cosmetic by comparison: the 20 call sites of decodeBody in
// this package discard the error and answer 422 "invalid_body", so an
// oversized body is reported the same way a malformed one is. That is vague
// rather than wrong - "unprocessable" does cover "too big" - unlike prm, which
// said "malformed JSON body" to a body that was not malformed, and was fixed.
// Changing it here means routing 20 sites in 8 files through a helper that
// writes the response, which is a refactor, and mixing a refactor into a
// security fix makes both harder to review.
//
// So it stays, with this test so that the next person finds the decision
// rather than the symptom. If it is ever changed, this test fails and points
// at the issue.
func TestOversizedBodyIsRefusedAs422(t *testing.T) {
	e := newTestEnv(t, nil)

	// Over httpx.MaxBodyBytes (4 MB). Finite on purpose: this module is tested
	// through a real HTTP server, and a body that never ends would leave the
	// client writing into a connection the handler has already answered on.
	huge := map[string]string{"name": strings.Repeat("A", 5<<20)}

	code, body := e.do(t, "POST", "/folders", e.user, e.pass, huge)

	if code != 422 {
		t.Fatalf("status = %d, want 422: a 413 here means the fix of #152 reached this module too, which is good - update this test and close the follow-up", code)
	}
	if !strings.Contains(string(body), "invalid_body") && !strings.Contains(string(body), "invalid_folder_name") {
		t.Fatalf("body = %q, want the message this module already answered", body)
	}
}
