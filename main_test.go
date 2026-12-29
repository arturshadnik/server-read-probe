package main

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRatio(t *testing.T) {
	cases := []struct {
		direct, cached time.Duration
		want           string
	}{
		{10 * time.Millisecond, 2 * time.Millisecond, "5.0x"},
		{time.Millisecond, 2 * time.Millisecond, "0.50x"},
		{0, time.Millisecond, "n/a"},
		{time.Millisecond, 0, "n/a"},
	}
	for _, c := range cases {
		if got := ratio(c.direct, c.cached); got != c.want {
			t.Errorf("ratio(%v, %v) = %q, want %q", c.direct, c.cached, got, c.want)
		}
	}
}

func TestFormatDur(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{500 * time.Microsecond, "500µs"},
		{1500 * time.Microsecond, "1.50ms"},
		{0, "0ns"},
		{400 * time.Nanosecond, "400ns"},
	}
	for _, c := range cases {
		if got := formatDur(c.d); got != c.want {
			t.Errorf("formatDur(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestSummarize(t *testing.T) {
	want := "mean=    2.00ms min=    1.00ms p50=    2.00ms max=    3.00ms"
	got := summarize([]time.Duration{time.Millisecond, 3 * time.Millisecond, 2 * time.Millisecond})
	if got != want {
		t.Errorf("summarize = %q, want %q", got, want)
	}
	if got := summarize(nil); got != "mean=       n/a min=       n/a p50=       n/a max=       n/a" {
		t.Errorf("summarize(nil) = %q", got)
	}
}

func TestMeasure(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"}},
	).Build()

	var configmaps kindSpec
	for _, k := range kinds {
		if k.name == "configmaps" {
			configmaps = k
		}
	}

	res := measure(context.Background(), reader{name: "test", r: c}, configmaps)
	if res.listErr != nil || res.getErr != nil {
		t.Fatalf("unexpected errors: list=%v get=%v", res.listErr, res.getErr)
	}
	if res.items != 2 {
		t.Errorf("items = %d, want 2", res.items)
	}
	if len(res.lists) != *iterations || len(res.gets) != *iterations {
		t.Errorf("got %d lists and %d gets, want %d each", len(res.lists), len(res.gets), *iterations)
	}
}
