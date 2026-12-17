package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/keleyaa/subweb/internal/engine/inspect"
	"github.com/keleyaa/subweb/internal/engine/ir"
)

func TestConversionBoundsRepeatedWarnings(t *testing.T) {
	const tail = "[General]\ndns-server=192.0.2.53\n"
	const head = "[Proxy]\nok = trojan, n.example, 443, password=test\n"
	const rows = (4<<20 - len(head) - len(tail)) / 3
	e := New(stubFetcher{head + strings.Repeat("q=\n", rows) + tail}, nil)
	opts := ir.ConversionOptions{SourceURLs: []string{"https://one.example/sub"}, Target: ir.TargetClash, Preserve: true}
	out, err := e.Convert(t.Context(), opts)
	if err != nil || len(out.Meta.Warnings) != 1 || !strings.Contains(out.Meta.Warnings[0], strconv.Itoa(rows)) {
		t.Fatalf("conversion warning count=%d err=%v", len(out.Meta.Warnings), err)
	}
	diag, err := e.Inspect(t.Context(), opts)
	t.Logf("rows=%d inspect bytes=%d warnings=%d", rows, len(diag.Body), len(diag.Meta.Warnings))
	var report inspect.Report
	if err != nil || json.Unmarshal(diag.Body, &report) != nil || report.DNSStatus != "translated" ||
		len(diag.Body) >= 1<<20 || report.InputNodes != rows+1 || report.OutputNodes != 1 || len(report.FilteredNodes) != inspect.MaxFilteredNodes ||
		len(report.Warnings) != 2 || !slices.Contains(report.Warnings, out.Meta.Warnings[0]) ||
		!slices.Contains(report.Warnings, "另有 "+strconv.Itoa(rows-inspect.MaxFilteredNodes)+" 个节点被过滤") {
		t.Errorf("inspection size=%d DNS=%s warning count=%d err=%v", len(diag.Body), report.DNSStatus, len(report.Warnings), err)
	}
}

func TestMergedNodeBudget(t *testing.T) {
	const src = "https://one.example/sub"
	e := New(stubFetcher{strings.Repeat("trojan://p@proxy.example:443#n\n", 5000)}, nil)
	opts := ir.ConversionOptions{Target: ir.TargetMixed, SourceURLs: strings.Fields(strings.Repeat(src+" ", 10))}
	for _, inspect := range []bool{false, true} {
		run := e.Convert
		if inspect {
			run = e.Inspect
		}
		_, err := run(t.Context(), opts)
		var failure Error
		if !errors.As(err, &failure) || failure.Status != http.StatusUnprocessableEntity || failure.Code != "too_many_nodes" || failure.Detail != "合并后的节点数超过上限 "+strconv.Itoa(maxCombinedNodes) {
			t.Errorf("inspect=%v expected node budget error, got %v", inspect, err)
		}
	}
}

func TestEngineWarningsSurviveParserLimit(t *testing.T) {
	var src strings.Builder
	src.WriteString("[Proxy]\ns = snell, n.example, 443, psk=test, version=4, udp=false\n")
	for i := 0; i < 100; i++ {
		src.WriteString("bad" + strconv.Itoa(i) + "=\n")
	}
	e := New(stubFetcher{src.String()}, nil)
	opts := ir.ConversionOptions{Target: ir.TargetSurge6, SourceURLs: []string{"https://source.example/s"}}
	for _, run := range []func(context.Context, ir.ConversionOptions) (Output, error){e.Convert, e.Inspect} {
		out, err := run(t.Context(), opts)
		w := out.Meta.Warnings
		if err != nil || len(w) != 101 || !strings.Contains(w[99], "关闭 UDP") || w[100] != "另有 1 种告警已省略（共 1 次）" {
			t.Errorf("late warning lost, count=%d err=%v", len(w), err)
		}
	}
}

func TestInspectionBoundsFilteredNodes(t *testing.T) {
	e := New(nil, nil)
	const node = "trojan://test@proxy.example:443#"
	for _, name := range []string{"example", strings.Repeat("长", 200), strings.Repeat("&", 600)} {
		source := strings.Repeat(node+name+"\n", 1000)
		opts := ir.ConversionOptions{Target: ir.TargetClash, Include: "^definitely-no-match$"}
		for range 10 {
			opts.SourceURLs = append(opts.SourceURLs, source)
		}
		out, err := e.Inspect(t.Context(), opts)
		var r inspect.Report
		if err != nil || json.Unmarshal(out.Body, &r) != nil {
			t.Fatalf("inspect: %v", err)
		}
		t.Logf("name bytes=%d filtered=%d response=%d", len(name), len(r.FilteredNodes), len(out.Body))
		if len(out.Body) >= 100000 || r.InputNodes != 10000 || r.OutputNodes != 0 || len(r.FilteredNodes) != 100 ||
			!slices.Contains(r.Warnings, "另有 9900 个节点被过滤") || !slices.Equal(out.Meta.Warnings, r.Warnings) {
			t.Errorf("unbounded or missing diagnostics: input=%d output=%d warnings=%v", r.InputNodes, r.OutputNodes, r.Warnings)
		}
		if len(r.FilteredNodes) > 0 && (strings.ContainsRune(r.FilteredNodes[0].Name, '�') || r.FilteredNodes[0].Reason != "未匹配包含表达式") {
			t.Error("invalid filtered node detail")
		}
	}
}

func TestFilterSummaryDoesNotChangeConversion(t *testing.T) {
	e := New(nil, nil)
	const keep = "trojan://test@proxy.example:443#keep"
	const drop = "trojan://test@proxy.example:443#drop\n"
	opts := ir.ConversionOptions{Target: ir.TargetClash, SourceURLs: []string{keep}, Include: "^keep$"}
	clean, err := e.Convert(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{2, 100, 101} {
		opts.SourceURLs = []string{strings.Repeat(drop, count) + keep}
		out, err := e.Convert(t.Context(), opts)
		if err != nil || string(out.Body) != string(clean.Body) || !slices.Equal(clean.Meta.Warnings, out.Meta.Warnings) {
			t.Errorf("%d: conversion changed: %v", count, err)
		}
		diag, err := e.Inspect(t.Context(), opts)
		var r inspect.Report
		if err != nil || json.Unmarshal(diag.Body, &r) != nil || len(r.FilteredNodes) != min(100, count) || r.FilteredNodes[0].Name != "drop" ||
			r.FilteredNodes[0].Reason != "未匹配包含表达式" || slices.Contains(r.Warnings, "另有 1 个节点被过滤") != (count > 100) {
			t.Errorf("%d: missing filter diagnostics: %v", count, err)
		}
	}
}

func TestHTTPSProxyWarningSurvivesEarlierSourceLimit(t *testing.T) {
	var src strings.Builder
	src.WriteString("[Proxy]\nnode = trojan, n.example, 443, password=test\n")
	for i := range 110 {
		src.WriteString("bad" + strconv.Itoa(i) + "=\n")
	}
	e := New(stubFetcher{src.String()}, nil)
	o := ir.ConversionOptions{Target: ir.TargetClash, NodeListOnly: true, SourceURLs: []string{"https://source.example/sub", "https://fixture-user:fixture-secret@proxy.example:443/"}}
	for _, run := range []func(context.Context, ir.ConversionOptions) (Output, error){e.Convert, e.Inspect} {
		out, err := run(t.Context(), o)
		w := strings.Join(out.Meta.Warnings, " ")
		if err != nil || len(out.Meta.Warnings) != 101 || !strings.Contains(w, "作为 HTTPS 代理节点") || strings.Contains(w, "fixture-") {
			t.Errorf("warning missing: count=%d, %v", len(out.Meta.Warnings), err)
		}
	}
}
