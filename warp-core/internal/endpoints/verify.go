package endpoints

import (
	"context"
	"fmt"
	"time"
)

// Verdict is the answer to "may we call this endpoint <country>?".
type Verdict string

const (
	// VerdictUnknown means nothing was measured yet: the UI must say
	// "نامشخص" and claim nothing.
	VerdictUnknown Verdict = "unknown"
	// VerdictVerified means trace agreed with the wanted country.
	VerdictVerified Verdict = "verified"
	// VerdictMismatch means we looked, and the exit was somewhere else.
	VerdictMismatch Verdict = "mismatch"
	// VerdictWarpOff means the request did not leave through WARP at all.
	VerdictWarpOff Verdict = "warp_off"
)

// Verification is the result of reading trace through one endpoint.
type Verification struct {
	Verdict Verdict `json:"verdict"`
	Want    string  `json:"want,omitempty"`
	Got     string  `json:"got,omitempty"`
	Colo    string  `json:"colo,omitempty"`
	Warp    string  `json:"warp,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

// OK reports whether the country claim survived the check.
func (v Verification) OK() bool { return v.Verdict == VerdictVerified }

// Judge compares a trace answer with the country the user asked for.
//
// The order matters: warp=on is checked first. Without it we were not inside a
// tunnel, so whatever country the answer names is the user's own connection and
// must never be shown as a WARP exit.
func Judge(want string, t Trace) Verification {
	v := Verification{Want: want, Got: t.Loc, Colo: t.Colo, Warp: t.Warp}

	if t.Warp != "on" {
		v.Verdict = VerdictWarpOff
		v.Reason = "trace reports warp=" + valueOr(t.Warp, "(missing)") + "; traffic did not leave through WARP"
		return v
	}

	code := NormalizeCountry(want)
	if want == "" || want == CountryAuto {
		v.Verdict = VerdictVerified
		v.Reason = "loc=" + t.Loc + " through warp=on"
		return v
	}
	if code == "" {
		v.Verdict = VerdictUnknown
		v.Reason = fmt.Sprintf("%q is not a country code", want)
		return v
	}
	if t.Loc == "XX" {
		v.Verdict = VerdictMismatch
		v.Reason = "Cloudflare could not tell the exit country (loc=XX)"
		return v
	}
	if t.Loc == code {
		v.Verdict = VerdictVerified
		v.Reason = "loc=" + t.Loc + " matches " + code
		return v
	}

	v.Verdict = VerdictMismatch
	v.Reason = fmt.Sprintf("wanted %s, trace reported loc=%s", code, t.Loc)
	return v
}

// Tracer reads trace through a candidate endpoint. internal/route/wireguard
// implements it by bringing the tunnel up for a moment and fetching VerifyURL
// inside it; tests implement it with a canned answer.
type Tracer interface {
	Trace(ctx context.Context, c Candidate) (Trace, error)
}

// Verify attaches the measurement to the candidate. Loc and Colo are facts, so
// they are recorded even when the country does not match (that is exactly what
// the UI needs for "تأیید نشد"); VerifiedAt is only set when the claim survived.
func Verify(ctx context.Context, tracer Tracer, c Candidate, want string, now time.Time) (Candidate, Verification, error) {
	t, err := tracer.Trace(ctx, c)
	if err != nil {
		return c, Verification{Verdict: VerdictUnknown, Want: want, Reason: err.Error()}, err
	}

	v := Judge(want, t)
	c.Loc = t.Loc
	c.Colo = t.Colo
	if v.OK() {
		c.VerifiedAt = now
	}
	return c, v, nil
}

func valueOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
