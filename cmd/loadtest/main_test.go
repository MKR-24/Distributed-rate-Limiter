package main

import (
	"strings"
	"testing"
	"time"
)

func TestJudge(t *testing.T) {
	for _, test := range []struct {
		name                                 string
		total, allowed, limit, limitWithJump int
		want                                 string
		ok                                   bool
	}{
		{"at the limit", 180000, 10000, 10000, 10000, "PASS", true},
		{"over the limit", 180000, 10050, 10000, 10000, "FAIL", false},
		{"a jump explains the excess", 180000, 10050, 10000, 10050, "INCONCLUSIVE", false},
		{"a jump explains only part of it", 180000, 10051, 10000, 10050, "FAIL", false},
		{"at the limit despite a jump", 180000, 10000, 10000, 10050, "PASS", true},
		{"limit not reached", 500, 500, 10000, 10000, "NOTE", true},
	} {
		verdict, ok := judge(test.total, test.allowed, test.limit, test.limitWithJump)
		if !strings.HasPrefix(verdict, test.want) || ok != test.ok {
			t.Errorf("%s: got %q, %v, want %s, %v", test.name, verdict, ok, test.want, test.ok)
		}
	}
}

func TestJumpCounter_AddsForwardJumpsOnly(t *testing.T) {
	var jumps jumpCounter
	for _, offset := range []time.Duration{0, 50 * time.Microsecond, 600 * time.Millisecond, 600 * time.Millisecond, 100 * time.Millisecond, 300 * time.Millisecond} {
		jumps.add(offset)
	}
	if want := 800 * time.Millisecond; jumps.forward.Round(time.Millisecond) != want {
		t.Errorf("got %v, want %v", jumps.forward, want)
	}
}

func TestJumpCounter_AddsSmallStepsAndDrift(t *testing.T) {
	var jumps jumpCounter
	for i := 0; i <= 3000; i++ { // 60 s: 0.15 s steps as seen under WSL2, plus 0.1 ms of drift per check
		offset := time.Duration(i) * 100 * time.Microsecond
		offset += time.Duration(i/1000) * 150 * time.Millisecond
		jumps.add(offset)
	}
	if want := 750 * time.Millisecond; (jumps.forward - want).Abs() > 2*time.Millisecond {
		t.Errorf("got %v, want %v", jumps.forward, want)
	}
}
