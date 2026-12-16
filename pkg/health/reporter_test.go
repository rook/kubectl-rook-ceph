/*
Copyright 2026 The Rook Authors. All rights reserved.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package health

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// captureOutput redirects os.Stdout and os.Stderr to one pipe, runs fn, and
// returns everything that was printed to either of them.
func captureOutput(t *testing.T, fn func()) string {
	t.Helper()

	origNoColor := color.NoColor
	color.NoColor = true
	defer func() { color.NoColor = origNoColor }()

	oldStdout, oldStderr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stdout, os.Stderr = w, w

	var out []byte
	var readErr error
	done := make(chan struct{})
	go func() {
		out, readErr = io.ReadAll(r)
		close(done)
	}()

	cleaned := false
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		_ = w.Close()
		<-done
		_ = r.Close()
		os.Stdout, os.Stderr = oldStdout, oldStderr
	}
	defer cleanup()

	fn()
	cleanup()

	if readErr != nil {
		t.Fatalf("failed to read captured output: %v", readErr)
	}
	return string(out)
}

func TestStatusIcon(t *testing.T) {
	tests := []struct {
		status   CheckStatus
		expected string
	}{
		{StatusOK, "[OK]"},
		{StatusWarning, "[!!]"},
		{StatusCritical, "[XX]"},
		{StatusError, "[XX]"},
		{CheckStatus(99), "[XX]"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.expected, statusIcon(tt.status))
	}
}

func TestStatusLabel(t *testing.T) {
	tests := []struct {
		status   CheckStatus
		expected string
	}{
		{StatusOK, "OK"},
		{StatusWarning, "WARNING"},
		{StatusCritical, "CRITICAL"},
		{StatusError, "ERROR"},
		{CheckStatus(99), "ERROR"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.expected, statusLabel(tt.status))
	}
}

func TestCountByStatus(t *testing.T) {
	results := []CheckResult{
		{Status: StatusOK},
		{Status: StatusOK},
		{Status: StatusWarning},
		{Status: StatusCritical},
		{Status: StatusError},
	}
	ok, warning, critical, errCount := countByStatus(results)
	assert.Equal(t, 2, ok)
	assert.Equal(t, 1, warning)
	assert.Equal(t, 1, critical)
	assert.Equal(t, 1, errCount)
}

func TestGroupByCategory(t *testing.T) {
	results := []CheckResult{
		{Name: "A", Category: "Storage"},
		{Name: "B", Category: "K8s Resources"},
		{Name: "C", Category: "Storage"},
		{Name: "D", Category: "Network"},
	}
	grouped := groupByCategory(results)
	assert.Len(t, grouped["Storage"], 2)
	assert.Len(t, grouped["K8s Resources"], 1)
	assert.Len(t, grouped["Network"], 1)
}

func TestSeverityOrdering(t *testing.T) {
	assert.Less(t, severityRank(StatusError), severityRank(StatusCritical))
	assert.Less(t, severityRank(StatusCritical), severityRank(StatusWarning))
	assert.Less(t, severityRank(StatusWarning), severityRank(StatusOK))
}

func TestPrintCategorySortsBySeverity(t *testing.T) {
	results := []CheckResult{
		{Name: "OKCheck", Status: StatusOK, Message: "good"},
		{Name: "CritCheck", Status: StatusCritical, Message: "bad"},
		{Name: "WarnCheck", Status: StatusWarning, Message: "meh"},
	}

	output := captureOutput(t, func() {
		printCategory("Storage", results, true)
	})

	critIdx := strings.Index(output, "CritCheck")
	warnIdx := strings.Index(output, "WarnCheck")
	okIdx := strings.Index(output, "OKCheck")

	assert.NotEqual(t, -1, critIdx, "CritCheck not found in output")
	assert.NotEqual(t, -1, warnIdx, "WarnCheck not found in output")
	assert.NotEqual(t, -1, okIdx, "OKCheck not found in output")

	assert.Greater(t, warnIdx, critIdx, "Critical should appear before Warning")
	assert.Greater(t, okIdx, warnIdx, "Warning should appear before OK")
}

func TestPrintCheckResultWithItems(t *testing.T) {
	result := CheckResult{
		Name:    "Mon Distribution",
		Status:  StatusOK,
		Message: "3 mon pods on 3 nodes",
		Items: []CheckItem{
			{Name: "mon-a", Status: "Running", Node: "node1"},
			{Name: "mon-b", Status: "Running", Node: "node2"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, true)
	})

	assert.Contains(t, output, "[OK]")
	assert.Contains(t, output, "Mon Distribution")
	assert.Contains(t, output, "3 mon pods on 3 nodes")
	assert.Contains(t, output, "mon-a -> node1 (Running)")
	assert.Contains(t, output, "mon-b -> node2 (Running)")
}

func TestPrintCheckResultItemWithoutNode(t *testing.T) {
	result := CheckResult{
		Name:    "SomeCheck",
		Status:  StatusWarning,
		Message: "issue found",
		Items: []CheckItem{
			{Name: "resource-1", Status: "Pending"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, true)
	})

	assert.Contains(t, output, "resource-1 (Pending)")
	assert.NotContains(t, output, "->")
}

func TestPrintCheckResultWithDetails(t *testing.T) {
	result := CheckResult{
		Name:    "PG Status",
		Status:  StatusOK,
		Message: "128 PGs active+clean",
		Details: []string{"PgState: active+clean, PgCount: 128"},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, true)
	})

	assert.Contains(t, output, "Details:")
	assert.Contains(t, output, "- PgState: active+clean, PgCount: 128")
}

func TestPrintSummaryWithError(t *testing.T) {
	results := []CheckResult{
		{Status: StatusOK},
		{Name: "TestCheck", Status: StatusError, Message: "failed to get ceph status"},
	}

	output := captureOutput(t, func() {
		printSummary(results)
	})

	assert.Contains(t, output, "Total Checks: 2")
	assert.Contains(t, output, "OK:")
	assert.Contains(t, output, "Error:")
	assert.Contains(t, output, "failed")
}

func TestPrintSummaryWithoutError(t *testing.T) {
	results := []CheckResult{
		{Status: StatusOK},
		{Status: StatusWarning},
	}

	output := captureOutput(t, func() {
		printSummary(results)
	})

	assert.Contains(t, output, "Total Checks: 2")
	assert.NotContains(t, output, "Error")
}

func TestPrintReportErrorsOnUnknownCategories(t *testing.T) {
	results := []CheckResult{
		{Name: "Check1", Category: "Storage", Status: StatusOK, Message: "ok"},
		{Name: "Check2", Category: "CustomCategory", Status: StatusWarning, Message: "warn"},
	}

	output := captureOutput(t, func() {
		printReport("test-ns", results, true, true)
	})

	assert.Contains(t, output, "Storage")
	assert.Contains(t, output, `unknown category "CustomCategory"`)
}

func TestPrintReportFullOutput(t *testing.T) {
	results := []CheckResult{
		{Name: "Ceph Cluster Health", Category: "Storage", Status: StatusOK, Message: "HEALTH_OK"},
		{
			Name: "Mon Distribution", Category: "K8s Resources", Status: StatusWarning, Message: "2 mon pods on 2 nodes (at least 3 recommended)",
			Items: []CheckItem{
				{Name: "mon-a", Status: "Running", Node: "node1"},
				{Name: "mon-b", Status: "Running", Node: "node1"},
			},
		},
		{Name: "MGR Status", Category: "K8s Resources", Status: StatusOK, Message: "1 mgr pod(s) running"},
	}

	output := captureOutput(t, func() {
		printReport("rook-ceph", results, true, true)
	})

	assert.Contains(t, output, "CLUSTER HEALTH REPORT")
	assert.Contains(t, output, "Namespace: rook-ceph")
	assert.Contains(t, output, "Total Checks: 3")
	assert.Contains(t, output, "OK:")
	assert.Contains(t, output, "Warning:")
	assert.NotContains(t, output, "Critical:")

	assert.Contains(t, output, "HEALTH_OK")
	assert.Contains(t, output, "2 mon pods on 2 nodes")
	assert.Contains(t, output, "mon-a -> node1 (Running)")

	storageIdx := strings.Index(output, "Storage")
	computeIdx := strings.Index(output, "K8s Resources")

	assert.NotEqual(t, -1, storageIdx, "Storage category not found in output")
	assert.NotEqual(t, -1, computeIdx, "Compute category not found in output")

	assert.Greater(t, computeIdx, storageIdx, "Storage should appear before Compute")

	monIdx := strings.Index(output, "Mon Distribution")
	mgrIdx := strings.Index(output, "MGR Status")

	assert.NotEqual(t, -1, monIdx, "MonDistribution not found in output")
	assert.NotEqual(t, -1, mgrIdx, "MGRStatus not found in output")

	assert.Greater(t, mgrIdx, monIdx, "Warning checks should appear before OK within Compute")

	summaryIdx := strings.Index(output, "SUMMARY")
	assert.NotEqual(t, -1, summaryIdx, "SUMMARY not found in output")
	assert.Greater(t, summaryIdx, computeIdx, "Summary should appear after all categories")
}

func TestPrintReportWritesToStdout(t *testing.T) {
	results := []CheckResult{
		{Name: "Ceph Cluster Health", Category: "Storage", Status: StatusOK, Message: "HEALTH_OK"},
	}

	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			printReport("rook-ceph", results, false, true)
		})
	})

	assert.Contains(t, stdout, "CLUSTER HEALTH REPORT")
	assert.Contains(t, stdout, "Ceph Cluster Health")
	assert.Contains(t, stdout, "SUMMARY")
	assert.Empty(t, stderr, "a healthy report must not write to stderr")
}

func TestPrintSummaryErrorGoesToStderr(t *testing.T) {
	results := []CheckResult{
		{Name: "TestCheck", Status: StatusError, Message: "failed to get ceph status"},
	}

	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			printSummary(results)
		})
	})

	assert.Contains(t, stdout, "SUMMARY")
	assert.Contains(t, stderr, "check TestCheck failed")
	assert.NotContains(t, stdout, "check TestCheck failed")
}

func TestPrintReportSkipsHeaderWhenFalse(t *testing.T) {
	results := []CheckResult{
		{Name: "Ceph Cluster Health", Category: "Storage", Status: StatusOK, Message: "HEALTH_OK"},
	}

	output := captureOutput(t, func() {
		printReport("rook-ceph", results, false, false)
	})

	assert.NotContains(t, output, "CLUSTER HEALTH REPORT")
	assert.NotContains(t, output, "Generated:")
	assert.NotContains(t, output, "Namespace: rook-ceph")
	assert.Contains(t, output, "Storage")
	assert.Contains(t, output, "SUMMARY")
}

func TestPrintCheckResultVerboseFalseHidesItems(t *testing.T) {
	result := CheckResult{
		Name:    "Mon Distribution",
		Status:  StatusOK,
		Message: "3 mon pods on 3 nodes",
		Details: []string{"some detail"},
		Items: []CheckItem{
			{Name: "mon-a", Status: "Running", Node: "node1"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, false)
	})

	assert.Contains(t, output, "Mon Distribution")
	assert.Contains(t, output, "3 mon pods on 3 nodes")
	assert.NotContains(t, output, "Details:")
	assert.NotContains(t, output, "some detail")
	assert.NotContains(t, output, "Items:")
	assert.NotContains(t, output, "mon-a")
}

func TestPrintCheckResultVerboseTrueShowsItems(t *testing.T) {
	result := CheckResult{
		Name:    "Mon Distribution",
		Status:  StatusOK,
		Message: "3 mon pods on 3 nodes",
		Items: []CheckItem{
			{Name: "mon-a", Status: "Running", Node: "node1"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, true)
	})

	assert.Contains(t, output, "Items:")
	assert.Contains(t, output, "mon-a -> node1 (Running)")
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stderr = w

	var out []byte
	done := make(chan struct{})
	go func() {
		out, _ = io.ReadAll(r)
		close(done)
	}()

	fn()
	_ = w.Close()
	<-done
	_ = r.Close()
	os.Stderr = old

	return string(out)
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	os.Stdout = w

	var out []byte
	done := make(chan struct{})
	go func() {
		out, _ = io.ReadAll(r)
		close(done)
	}()

	fn()
	_ = w.Close()
	<-done
	_ = r.Close()
	os.Stdout = old

	return string(out)
}

func TestCheckStatusMarshalJSON(t *testing.T) {
	tests := []struct {
		status   CheckStatus
		expected string
	}{
		{StatusOK, `"ok"`},
		{StatusWarning, `"warning"`},
		{StatusCritical, `"critical"`},
		{StatusError, `"error"`},
	}
	for _, tt := range tests {
		data, err := json.Marshal(tt.status)
		require.NoError(t, err)
		assert.Equal(t, tt.expected, string(data))
	}
}

func TestCheckStatusUnmarshalJSON(t *testing.T) {
	tests := []struct {
		input    string
		expected CheckStatus
	}{
		{`"ok"`, StatusOK},
		{`"warning"`, StatusWarning},
		{`"critical"`, StatusCritical},
		{`"error"`, StatusError},
	}
	for _, tt := range tests {
		var s CheckStatus
		err := json.Unmarshal([]byte(tt.input), &s)
		require.NoError(t, err)
		assert.Equal(t, tt.expected, s)
	}
}

func TestCheckStatusUnmarshalJSONInvalid(t *testing.T) {
	var s CheckStatus
	err := json.Unmarshal([]byte(`"bogus"`), &s)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown status")
}

func TestFormatReportJSON(t *testing.T) {
	results := []CheckResult{
		{
			Name:     "Ceph Cluster Health",
			Category: "Storage",
			Status:   StatusOK,
			Message:  "HEALTH_OK",
		},
		{
			Name:     "Mon Distribution",
			Category: "K8s Resources",
			Status:   StatusWarning,
			Message:  "2 mons on 2 nodes",
			Details:  []string{"2/3 mons in quorum"},
			Items: []CheckItem{
				{Name: "mon-a", Status: "Running", Node: "node1"},
				{Name: "mon-b", Status: "Running", Node: "node2"},
			},
		},
	}

	stdout := captureStdout(t, func() {
		formatReport("rook-ceph", results, "json", false, true)
	})

	var report HealthReport
	err := json.Unmarshal([]byte(stdout), &report)
	require.NoError(t, err)

	assert.Equal(t, "rook-ceph", report.Namespace)
	assert.False(t, report.Timestamp.IsZero())
	require.Len(t, report.Checks, 2)

	assert.Equal(t, "Ceph Cluster Health", report.Checks[0].Name)
	assert.Equal(t, StatusOK, report.Checks[0].Status)
	assert.Empty(t, report.Checks[0].Details)

	assert.Equal(t, "Mon Distribution", report.Checks[1].Name)
	assert.Equal(t, StatusWarning, report.Checks[1].Status)
	assert.Equal(t, []string{"2/3 mons in quorum"}, report.Checks[1].Details)
	require.Len(t, report.Checks[1].Items, 2)
	assert.Equal(t, "mon-a", report.Checks[1].Items[0].Name)
	assert.Equal(t, "node1", report.Checks[1].Items[0].Node)

	assert.Equal(t, 2, report.Summary.Total)
	assert.Equal(t, 1, report.Summary.OK)
	assert.Equal(t, 1, report.Summary.Warning)
	assert.Equal(t, 0, report.Summary.Critical)
	assert.Equal(t, 0, report.Summary.Error)
}

func TestFormatReportJSONStatusAsString(t *testing.T) {
	results := []CheckResult{
		{Name: "Test", Category: "Storage", Status: StatusWarning, Message: "warn"},
	}

	stdout := captureStdout(t, func() {
		formatReport("ns", results, "json", false, true)
	})

	assert.Contains(t, stdout, `"status": "warning"`)
	assert.NotContains(t, stdout, `"status": 1`)
}

func TestFormatReportJSONOmitsEmptyFields(t *testing.T) {
	results := []CheckResult{
		{Name: "Test", Category: "Storage", Status: StatusOK, Message: "ok"},
	}

	stdout := captureStdout(t, func() {
		formatReport("ns", results, "json", false, true)
	})

	assert.NotContains(t, stdout, `"details"`)
	assert.NotContains(t, stdout, `"items"`)
}

func TestFormatReportYAML(t *testing.T) {
	results := []CheckResult{
		{
			Name:     "PG Status",
			Category: "Storage",
			Status:   StatusOK,
			Message:  "128 PGs healthy",
			Details:  []string{"active+clean: 128"},
		},
	}

	stdout := captureStdout(t, func() {
		formatReport("rook-ceph", results, "yaml", false, true)
	})

	var report HealthReport
	err := yaml.Unmarshal([]byte(stdout), &report)
	require.NoError(t, err)

	assert.Equal(t, "rook-ceph", report.Namespace)
	require.Len(t, report.Checks, 1)
	assert.Equal(t, "PG Status", report.Checks[0].Name)
	assert.Equal(t, StatusOK, report.Checks[0].Status)
	assert.Equal(t, 1, report.Summary.Total)
	assert.Equal(t, 1, report.Summary.OK)
}

func TestFormatReportTextFallback(t *testing.T) {
	results := []CheckResult{
		{Name: "Test", Category: "Storage", Status: StatusOK, Message: "ok"},
	}

	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			formatReport("ns", results, "text", false, true)
		})
	})

	assert.Contains(t, stdout, "CLUSTER HEALTH REPORT")
	assert.Empty(t, stderr)
}

func TestPrintCheckResultItemWithDetails(t *testing.T) {
	result := CheckResult{
		Name:    "Network MTU Config",
		Status:  StatusOK,
		Message: "Network MTU 9000 consistent",
		Items: []CheckItem{
			{Name: "default/public-net", Details: "role=public, MTU 9000"},
			{Name: "default/private-net", Details: "role=cluster, MTU not specified, inherits from host NIC ens224"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, true)
	})

	assert.Contains(t, output, "Items:")
	assert.Contains(t, output, "default/public-net: role=public, MTU 9000")
	assert.Contains(t, output, "default/private-net: role=cluster, MTU not specified, inherits from host NIC ens224")
}

func TestPrintCheckResultItemWithDetailsHiddenInNonVerbose(t *testing.T) {
	result := CheckResult{
		Name:    "Network MTU Config",
		Status:  StatusOK,
		Message: "Network MTU 9000 consistent",
		Items: []CheckItem{
			{Name: "default/public-net", Details: "role=public, MTU 9000"},
		},
	}

	output := captureOutput(t, func() {
		printCheckResult(result, false)
	})

	assert.Contains(t, output, "Network MTU Config")
	assert.NotContains(t, output, "Items:")
	assert.NotContains(t, output, "default/public-net")
}
