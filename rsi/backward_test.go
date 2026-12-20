package rsi

import "testing"

func TestCreditAttributesOutsideToolToBootstrap(t *testing.T) {
	grad, ok := Credit(failOutside("calc"))
	if !ok {
		t.Fatal("expected a gradient")
	}
	if grad.SpanID != "bootstrap.job" || grad.Class != "tool_outside_workdir" {
		t.Fatalf("gradient = %+v", grad)
	}
	if grad.Param != "roles.bootstrap" {
		t.Fatalf("param = %s", grad.Param)
	}
	if grad.Magnitude <= 0 {
		t.Fatal("magnitude must be positive")
	}
}

func TestAggregateRequiresAgreement(t *testing.T) {
	one := Gradient{SpanID: "bootstrap.job", Class: "tool_outside_workdir", Residual: "outside", Magnitude: 1, Evidence: []string{"a"}}
	two := one
	two.Magnitude = 0.5
	two.Evidence = []string{"b"}
	got, ok := Aggregate([]Gradient{one, two}, 2)
	if !ok {
		t.Fatal("expected an aggregated gradient")
	}
	if got.SpanID != "bootstrap.job" || got.Class != "tool_outside_workdir" {
		t.Fatalf("gradient = %+v", got)
	}
	if diff := got.Magnitude - 0.75; diff < -0.0001 || diff > 0.0001 {
		t.Fatalf("magnitude = %v", got.Magnitude)
	}

	if _, ok := Aggregate([]Gradient{one}, 2); ok {
		t.Fatal("one tape must not pass the support threshold")
	}
	conflict := two
	conflict.Residual = "different cause"
	if _, ok := Aggregate([]Gradient{one, conflict}, 2); ok {
		t.Fatal("contradictory residuals must not produce a gradient")
	}
}
