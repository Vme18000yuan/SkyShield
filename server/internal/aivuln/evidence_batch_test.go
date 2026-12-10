package aivuln

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReportEvidenceCombinedLimit(t *testing.T) {
	for _, tc := range []struct {
		name           string
		files, traffic int
		allowed        bool
	}{
		{"nine files", 9, 0, true},
		{"hundred files", 100, 0, true},
		{"hundred exchanges", 0, 100, true},
		{"mixed boundary", 50, 50, true},
		{"mixed overflow", 60, 41, false},
		{"file overflow", 101, 0, false},
		{"traffic overflow", 0, 101, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := Report{URL: "https://example.test/api", VulnType: "Access control", Severity: "low", Summary: "Observed result", Evidence: "Saved observation"}
			for i := range tc.files {
				report.EvidencePaths = append(report.EvidencePaths, fmt.Sprintf("proof-%d.txt", i))
			}
			for i := range tc.traffic {
				report.TrafficIDs = append(report.TrafficIDs, fmt.Sprintf("exchange-%d", i))
			}
			err := validateReport(report)
			if (err == nil) != tc.allowed {
				t.Fatalf("files=%d traffic=%d allowed=%v: %v", tc.files, tc.traffic, tc.allowed, err)
			}
			if err != nil && (!strings.Contains(err.Error(), "合计最多 100 项") || !strings.Contains(err.Error(), fmt.Sprintf("当前 %d 项", tc.files+tc.traffic))) {
				t.Fatalf("count error is not actionable: %v", err)
			}
		})
	}
}

func TestEvidenceBatchExactSerializedLimit(t *testing.T) {
	var batch evidenceBatch
	if string(batch.json()) != "[]" {
		t.Fatal("empty snapshot must be a JSON array")
	}
	first := Evidence{Name: "first.txt", Source: "artifact", Text: "observed <value>\n"}
	last := Evidence{Name: "last.txt", Source: "artifact", Text: "x"}
	base, err := json.Marshal([]Evidence{first, last})
	if err != nil {
		t.Fatal(err)
	}
	// Include the array brackets, comma, field names and escaped content in the
	// boundary; raw text length alone must not decide whether the batch fits.
	last.Text += strings.Repeat("x", (16<<20)-len(base))
	want, err := json.Marshal([]Evidence{first, last})
	if err != nil || len(want) != 16<<20 {
		t.Fatalf("invalid boundary fixture: %d bytes, %v", len(want), err)
	}
	if err := batch.add(first); err != nil {
		t.Fatal(err)
	}
	if err := batch.add(last); err != nil {
		t.Fatalf("exactly 16 MiB rejected: %v", err)
	}
	if !bytes.Equal(batch.json(), want) {
		t.Fatal("saved bytes differ from the original evidence JSON")
	}
	if err := batch.add(Evidence{Name: "extra.txt", Source: "artifact"}); err == nil {
		t.Fatal("accepted a batch larger than 16 MiB")
	}
	if !bytes.Equal(batch.json(), want) {
		t.Fatal("rejected evidence changed the accepted batch")
	}
	var overflow evidenceBatch
	if err := overflow.add(first); err != nil {
		t.Fatal(err)
	}
	last.Text += "x"
	if err := overflow.add(last); err == nil || !strings.Contains(err.Error(), "16777217 字节") {
		t.Fatalf("one byte over the limit did not report the serialized size: %v", err)
	}
}

type batchTrafficReader func(context.Context, int, string, string) (string, string, error)

func (f batchTrafficReader) Exchange(ctx context.Context, user int, conversation, id string) (string, string, error) {
	return f(ctx, user, conversation, id)
}

func TestSnapshotPreservesHundredExchangesAndReportText(t *testing.T) {
	calls := 0
	service := &Service{Traffic: batchTrafficReader(func(_ context.Context, _ int, _, id string) (string, string, error) {
		calls++
		return "saved request " + id, "saved response " + id, nil
	})}
	report := Report{Evidence: "Observed evidence <value>\n", Request: "inline request", Response: "inline response"}
	for i := range 100 {
		report.TrafficIDs = append(report.TrafficIDs, fmt.Sprintf("exchange-%d", i))
	}
	body, err := service.snapshot(context.Background(), 1, "tenant", "conversation", report)
	if err != nil {
		t.Fatal(err)
	}
	var saved []Evidence
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if calls != 100 || len(saved) != 101 {
		t.Fatalf("evidence dropped: %d reads, %d saved items", calls, len(saved))
	}
	if saved[0].Text != report.Evidence || saved[0].Request != report.Request || saved[0].Response != report.Response {
		t.Fatal("inline report evidence was changed")
	}
	for i, item := range saved[1:] {
		id := report.TrafficIDs[i]
		if item.Request != "saved request "+id || item.Response != "saved response "+id {
			t.Fatalf("exchange %d was changed: %#v", i, item)
		}
	}
}

func TestSnapshotStopsOnEscapedJSONOverflowWithoutPartialResult(t *testing.T) {
	// These 20 exchanges contain only 5 MiB of text, but JSON HTML escaping
	// expands them beyond 16 MiB. The size limit must apply after escaping.
	text := strings.Repeat("<", 128<<10)
	calls := 0
	service := &Service{Traffic: batchTrafficReader(func(context.Context, int, string, string) (string, string, error) {
		calls++
		return text, text, nil
	})}
	report := Report{Evidence: "Observed evidence"}
	for i := range 20 {
		report.TrafficIDs = append(report.TrafficIDs, fmt.Sprintf("exchange-%d", i))
	}
	body, err := service.snapshot(context.Background(), 1, "tenant", "conversation", report)
	if err == nil || !strings.Contains(err.Error(), "16 MiB") || !strings.Contains(err.Error(), "分批提交") {
		t.Fatalf("serialized overflow was not reported: %v", err)
	}
	if body != nil {
		t.Fatal("oversized snapshot returned partial evidence")
	}
	if calls == 0 || calls >= len(report.TrafficIDs) {
		t.Fatalf("reads did not stop at the size limit: %d", calls)
	}
}
