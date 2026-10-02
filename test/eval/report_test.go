//go:build eval

package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleReport() Report {
	return Report{
		GeneratedAt: "2026-09-16T00:00:00Z",
		Builds: []BuildReport{{Label: "abc1234", SHA: "abc1234def", Scenarios: []ScenarioReport{
			{
				Name:        "environment-crosstalk",
				Description: "measures environment-selection collisions under concurrent `confluent login` sessions.",
				Sessions:    2,
				Trials:      5,
				Cells: []CellReport{
					{
						Name:    "shared",
						Metrics: CellMetrics{Trials: 5, CollisionRate: 0.5, CorruptionRate: 0, ErrorRate: 0, PassCaretK: 0},
						Trials: []TrialResult{
							{
								Trial: 0,
								Sessions: []SessionOutcome{
									{Session: 0, Intent: "env-596", Observed: "env-596", Verdict: VerdictOK},
									{
										Session: 1, Intent: "env-595", Observed: "env-596", Verdict: VerdictCollision,
										Detail: `acted on "env-596", intended "env-595" (clobbered by a concurrent session)`,
										Invocations: []Invocation{
											{Command: "login --url http://mock", ExitCode: 0, DurationMs: 12, Stderr: "warning: retrying connection"},
											{Command: "environment use env-595", ExitCode: 0, DurationMs: 8},
										},
									},
									{
										Session: 2, Intent: "env-596", Observed: "", Verdict: VerdictError,
										Detail: `"login --url http://mock" failed: exit 1: connection refused`,
										Invocations: []Invocation{
											{Command: "login --url http://mock", ExitCode: 1, DurationMs: 5},
										},
									},
								},
								AllPassed: false,
							},
						},
					},
					{
						Name:    "isolated",
						Metrics: CellMetrics{Trials: 5, CollisionRate: 0, CorruptionRate: 0, ErrorRate: 0, PassCaretK: 1},
						Trials: []TrialResult{
							{
								Trial: 0,
								Sessions: []SessionOutcome{
									{Session: 0, Intent: "env-596", Observed: "env-596", Verdict: VerdictOK},
									{Session: 1, Intent: "env-595", Observed: "env-595", Verdict: VerdictOK},
								},
								AllPassed: true,
							},
						},
					},
				},
			},
		}}},
	}
}

func TestReportWriteJSONRoundTrips(t *testing.T) {
	r := sampleReport()
	path := filepath.Join(t.TempDir(), "report.json")

	if err := r.WriteJSON(path); err != nil {
		t.Fatalf("write: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.GeneratedAt != r.GeneratedAt || len(got.Builds) != 1 || got.Builds[0].Label != "abc1234" || got.Builds[0].SHA != "abc1234def" {
		t.Fatalf("round-trip mismatch on header/build: %+v", got)
	}
	scenarios := got.Builds[0].Scenarios
	if len(scenarios) != 1 || len(scenarios[0].Cells) != 2 {
		t.Fatalf("round-trip mismatch on scenario/cell shape: %+v", got)
	}
	shared := scenarios[0].Cells[0]
	if shared.Name != "shared" || shared.Metrics.CollisionRate != 0.5 {
		t.Fatalf("round-trip mismatch on shared cell: %+v", shared)
	}
	if len(shared.Trials) != 1 || shared.Trials[0].Sessions[1].Verdict != VerdictCollision {
		t.Fatalf("round-trip mismatch on nested trial/session data: %+v", shared.Trials)
	}
}

func TestReportSummaryMentionsBothCells(t *testing.T) {
	r := sampleReport()

	s := r.Summary()

	if !strings.Contains(s, "shared") || !strings.Contains(s, "isolated") {
		t.Fatalf("summary missing a cell: %q", s)
	}
	if !strings.Contains(s, "build abc1234 (abc1234def)") {
		t.Fatalf("summary missing the per-build header: %q", s)
	}
}

func TestSessionRowClassTintsByVerdict(t *testing.T) {
	if got := sessionRowClass(VerdictOK); got != "clean" {
		t.Fatalf("sessionRowClass(ok) = %q, want clean", got)
	}
	for _, v := range []Verdict{VerdictCollision, VerdictCorruption, VerdictError} {
		if got := sessionRowClass(v); got != "dirty" {
			t.Fatalf("sessionRowClass(%s) = %q, want dirty", v, got)
		}
	}
}

func TestPageName(t *testing.T) {
	if got := pageName("split-3", "Auth Race"); got != "split-3--auth-race.html" {
		t.Errorf("pageName = %q", got)
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"environment-crosstalk":   "environment-crosstalk",
		"Environment Crosstalk!!": "environment-crosstalk",
		"  leading--trailing  ":   "leading-trailing",
		"multi   space___under":   "multi-space-under",
		"already-lower-case-slug": "already-lower-case-slug",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeifyPlainTextIsEscapedUnchanged(t *testing.T) {
	got := string(codeify("A & B < C"))
	if !strings.Contains(got, "&amp;") || !strings.Contains(got, "&lt;") {
		t.Fatalf("codeify did not escape plain text: %q", got)
	}
	if strings.Contains(got, "<code>") {
		t.Fatalf("codeify added <code> with no backticks in input: %q", got)
	}
}

func TestCodeifyRendersBalancedBacktickSpanAsCode(t *testing.T) {
	got := string(codeify("run `environment use` to switch"))
	if !strings.Contains(got, "<code>environment use</code>") {
		t.Fatalf("codeify did not render backtick span as <code>: %q", got)
	}
}

func TestCodeifyEscapesScriptTags(t *testing.T) {
	got := string(codeify("<script>alert(1)</script>"))
	if strings.Contains(got, "<script>") {
		t.Fatalf("codeify emitted unescaped <script>: %q", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Fatalf("codeify did not escape the script tag: %q", got)
	}
}

func TestCodeifyLeavesUnbalancedBacktickLiteral(t *testing.T) {
	got := string(codeify("it`s broken"))
	if strings.Contains(got, "<code>") {
		t.Fatalf("codeify should not emit <code> for an unbalanced backtick: %q", got)
	}
	if !strings.Contains(got, "`") {
		t.Fatalf("codeify should leave the lone backtick literal: %q", got)
	}
}

func TestCleanRuns(t *testing.T) {
	mixed := CellReport{Trials: []TrialResult{{AllPassed: true}, {AllPassed: false}, {AllPassed: true}}}
	if got := cleanRuns(mixed); got != "2 / 3" {
		t.Fatalf("cleanRuns(mixed) = %q, want %q", got, "2 / 3")
	}

	allClean := CellReport{Trials: []TrialResult{{AllPassed: true}, {AllPassed: true}}}
	if got := cleanRuns(allClean); got != "2 / 2" {
		t.Fatalf("cleanRuns(allClean) = %q, want %q", got, "2 / 2")
	}
}

func TestSharedDamage(t *testing.T) {
	mixed := CellReport{Metrics: CellMetrics{CollisionRate: 0.4, CorruptionRate: 0.2, ErrorRate: 0}}
	got := sharedDamage(mixed)
	if !strings.Contains(got, "collision") || !strings.Contains(got, "corruption") {
		t.Fatalf("sharedDamage(mixed) = %q, want mention of collision and corruption", got)
	}
	if strings.Contains(got, "error") {
		t.Fatalf("sharedDamage(mixed) = %q, should not mention error (rate is 0)", got)
	}

	clean := CellReport{Metrics: CellMetrics{}}
	if got := sharedDamage(clean); got != "none" {
		t.Fatalf("sharedDamage(clean) = %q, want %q", got, "none")
	}
}

func TestReportTemplatesParseAndResolveNames(t *testing.T) {
	for _, name := range []string{"index", "scenario", "styles"} {
		if reportTemplates.Lookup(name) == nil {
			t.Fatalf("template %q not found in the parsed embedded set", name)
		}
	}
}

func TestWriteHTMLReportGeneratesIndexAndScenarioPages(t *testing.T) {
	r := sampleReport()
	dir := t.TempDir()

	if err := r.WriteHTMLReport(dir); err != nil {
		t.Fatalf("WriteHTMLReport: %v", err)
	}

	indexData, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatalf("index.html not written: %v", err)
	}
	index := string(indexData)

	scenarioData, err := os.ReadFile(filepath.Join(dir, pageName("abc1234", "environment-crosstalk")))
	if err != nil {
		t.Fatalf("scenario page not written: %v", err)
	}
	scenario := string(scenarioData)

	if !strings.Contains(index, `href="abc1234--environment-crosstalk.html"`) {
		t.Fatalf("index.html does not link to the scenario page: %q", index)
	}
	if !strings.Contains(index, `<summary>abc1234 (abc1234def)</summary>`) {
		t.Fatalf("index.html does not show the build heading: %q", index)
	}
	if !strings.Contains(index, "clean runs") {
		t.Fatalf("index.html missing \"clean runs\" wording: %q", index)
	}
	for _, want := range []string{`<table class="matrix">`, `class="legend meta"`} {
		if !strings.Contains(index, want) {
			t.Fatalf("index.html missing %q: %q", want, index)
		}
	}

	for _, want := range []string{
		"badge-collision", // drill-down marker carried over from the single-page report
		"All builds",      // breadcrumb back to index.html
		"<code>",          // codeify rendered a backtick span from the description
	} {
		if !strings.Contains(scenario, want) {
			t.Fatalf("scenario page missing %q", want)
		}
	}

	for _, doc := range []string{index, scenario} {
		if !strings.Contains(doc, "prefers-color-scheme: dark") {
			t.Fatalf("expected page to be theme-aware (missing dark media query): %q", doc)
		}
	}
}

func TestWriteHTMLReportKeepsSameNamedScenariosOfDifferentBuildsApart(t *testing.T) {
	sc := sampleReport().Builds[0].Scenarios
	r := Report{GeneratedAt: "2026-09-16T00:00:00Z", Builds: []BuildReport{
		{Label: "main", Scenarios: sc},
		{Label: "tip", Scenarios: sc},
	}}
	dir := t.TempDir()

	if err := r.WriteHTMLReport(dir); err != nil {
		t.Fatalf("WriteHTMLReport: %v", err)
	}

	indexData, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	index := string(indexData)
	for _, label := range []string{"main", "tip"} {
		page := pageName(label, "environment-crosstalk")
		data, err := os.ReadFile(filepath.Join(dir, page))
		if err != nil {
			t.Fatalf("page for build %q not written: %v", label, err)
		}
		if !strings.Contains(index, `href="`+page+`"`) {
			t.Errorf("index.html does not link %s", page)
		}
		if !strings.Contains(index, `<details id="build-`+label+`"><summary>`+label+`</summary>`) {
			t.Errorf("index.html missing the heading for build %q", label)
		}
		if !strings.Contains(string(data), `build <span class="mono">`+label+`</span>`) {
			t.Errorf("%s does not name its own build %q", page, label)
		}
	}
}

func TestMatrixLabelsTipCellsByExpectation(t *testing.T) {
	dirty := CellReport{Name: "shared", Metrics: CellMetrics{Trials: 10, CollisionRate: 0.5}}
	clean := CellReport{Name: "shared", Metrics: CellMetrics{Trials: 10, PassCaretK: 1}}
	iso := CellReport{Name: "isolated", Metrics: CellMetrics{Trials: 10, PassCaretK: 1}}
	isoDirty := CellReport{Name: "isolated", Metrics: CellMetrics{Trials: 10, ErrorRate: 0.1, PassCaretK: 0.9}}
	sc := func(name, tip string, shared, isolated CellReport) ScenarioReport {
		return ScenarioReport{Name: name, Tip: tip, Cells: []CellReport{shared, isolated}}
	}
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{sc("a", "fixed", dirty, iso), sc("b", "still broken", dirty, iso), sc("c", "still broken", dirty, iso), sc("d", "unmeasured", dirty, isoDirty)}},
		{Label: "tip", Scenarios: []ScenarioReport{sc("a", "fixed", dirty, iso), sc("b", "still broken", dirty, iso), sc("c", "still broken", clean, iso), sc("d", "unmeasured", dirty, iso)}},
	}}

	rows := r.Matrix()

	if len(rows) != 4 {
		t.Fatalf("matrix has %d rows, want 4", len(rows))
	}
	wantTipBadges := map[string]string{"a": "REGRESSION", "b": "known", "c": "unexpected pass", "d": "no expectation"}
	for _, row := range rows {
		if got := row.Cells[1].Badge; got != wantTipBadges[row.Scenario] {
			t.Errorf("%s tip badge = %q, want %q", row.Scenario, got, wantTipBadges[row.Scenario])
		}
		if row.Cells[0].Badge != "" {
			t.Errorf("%s baseline cell should carry no expectation badge, got %q", row.Scenario, row.Cells[0].Badge)
		}
	}
	if !rows[3].Cells[0].IsolatedAnomaly {
		t.Error("an isolated cell with errors should mark the matrix cell")
	}
	if rows[0].Cells[1].Href != "tip--a.html" {
		t.Errorf("href = %q, want the drill-down page", rows[0].Cells[1].Href)
	}
}
