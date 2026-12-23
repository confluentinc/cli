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
	matrixStart := strings.Index(index, `<table class="matrix">`)
	if matrixStart < 0 {
		t.Fatalf("index.html has no matrix table: %q", index)
	}
	matrixSection := index[matrixStart : matrixStart+strings.Index(index[matrixStart:], "</table>")]
	for _, want := range []string{`href="abc1234--environment-crosstalk.html"`, `0 / 1`} {
		if !strings.Contains(matrixSection, want) {
			t.Fatalf("matrix section missing %q: %q", want, matrixSection)
		}
	}
	if !strings.Contains(index, `class="legend meta"`) {
		t.Fatalf("index.html missing the legend: %q", index)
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

func matrixScenario(name, tip string, shared, isolated CellReport) ScenarioReport {
	return ScenarioReport{Name: name, Tip: tip, Cells: []CellReport{shared, isolated}}
}

var (
	matrixDirtyShared = CellReport{Name: "shared", Metrics: CellMetrics{Trials: 10, CollisionRate: 0.5}}
	matrixErrorShared = CellReport{Name: "shared", Metrics: CellMetrics{Trials: 10, ErrorRate: 0.2, PassCaretK: 0.8}}
	matrixCleanShared = CellReport{Name: "shared", Metrics: CellMetrics{Trials: 10, PassCaretK: 1}}
	matrixCleanIso    = CellReport{Name: "isolated", Metrics: CellMetrics{Trials: 10, PassCaretK: 1}}
)

func TestMatrixTipBadgeFollowsTheHarnessAssertion(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{matrixScenario("a", "still broken", matrixDirtyShared, matrixCleanIso)}},
		{Label: "tip", Scenarios: []ScenarioReport{matrixScenario("a", "still broken", matrixErrorShared, matrixCleanIso)}},
	}}

	rows := r.Matrix()

	got := rows[0].Cells[1]
	if got.Badge == "known" || got.Class == "known" {
		t.Errorf("an error-only tip cell must not read as known (AssertTip flags it): %+v", got)
	}
	if got.Badge != "errors only" || got.Class != "warn" || got.Title != errorsOnlyTitle {
		t.Errorf("error-only tip cell = %+v, want warn / errors only / %q", got, errorsOnlyTitle)
	}
}

func TestMatrixCleanStillBrokenTipStaysUnexpectedPass(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{matrixScenario("a", "still broken", matrixDirtyShared, matrixCleanIso)}},
		{Label: "tip", Scenarios: []ScenarioReport{matrixScenario("a", "still broken", matrixCleanShared, matrixCleanIso)}},
	}}

	got := r.Matrix()[0].Cells[1]

	if got.Badge != "unexpected pass" || got.Class != "warn" {
		t.Errorf("clean still-broken tip = %+v, want warn / unexpected pass", got)
	}
}

func TestMatrixMiddleBuildErrorOnlyIsLabeledNotDamage(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "b0", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
		{Label: "b1", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixErrorShared, matrixCleanIso)}},
		{Label: "b2", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso)}},
	}}

	cells := r.Matrix()[0].Cells

	if got := cells[1]; got.Class != "warn" || got.Badge != "errors only" || got.Title != errorsOnlyTitle {
		t.Errorf("middle error-only cell = %+v, want warn / errors only / %q", got, errorsOnlyTitle)
	}
}

func TestMatrixDamagedCellTitleSummarizesTheDamage(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "b0", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
		{Label: "b1", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso)}},
	}}

	cells := r.Matrix()[0].Cells

	if cells[0].Title != "50.0% collision" {
		t.Errorf("damaged cell title = %q, want the damage summary", cells[0].Title)
	}
	if cells[1].Title != "" {
		t.Errorf("clean cell title = %q, want none", cells[1].Title)
	}
}

func TestMatrixMiddleBuildsAreReportOnly(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "b0", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
		{Label: "b1", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
		{Label: "b2", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso)}},
	}}

	cells := r.Matrix()[0].Cells

	if cells[1].Badge != "" || cells[1].Class != "bad" {
		t.Errorf("middle cell = %+v, want no badge and class bad", cells[1])
	}
	if cells[2].Badge != "" || cells[2].Class != "good" {
		t.Errorf("clean fixed tip cell = %+v, want no badge and class good", cells[2])
	}
}

func TestMatrixSingleBuildHasNoBadges(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "only", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
	}}

	cells := r.Matrix()[0].Cells

	if len(cells) != 1 || cells[0].Badge != "" {
		t.Errorf("cells = %+v, want one cell without a badge", cells)
	}
}

func TestMatrixMarksAScenarioMissingFromABuild(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixDirtyShared, matrixCleanIso)}},
		{Label: "tip"},
	}}

	cell := r.Matrix()[0].Cells[1]

	if cell.Text != "n/m" || cell.Class != "na" || cell.Href != "" || cell.Badge != "" {
		t.Errorf("missing cell = %+v, want n/m, class na, no href, no badge", cell)
	}
}

func TestMatrixShowsASkippedScenarioAsNotMeasuredWithItsReason(t *testing.T) {
	skipped := ScenarioReport{Name: "a", Tip: "fixed", Skipped: "re-login is not neutral on this build: lost"}
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{skipped}},
		{Label: "tip", Scenarios: []ScenarioReport{matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso)}},
	}}

	cells := r.Matrix()[0].Cells

	if cells[0].Text != "n/m" || cells[0].Class != "na" || cells[0].Badge != "" || cells[0].IsolatedAnomaly {
		t.Errorf("skipped cell = %+v, want n/m, class na, no badge, no anomaly", cells[0])
	}
	if cells[0].Title != skipped.Skipped {
		t.Errorf("skipped cell title = %q, want the skip reason", cells[0].Title)
	}
	if cells[1].Text == "n/m" {
		t.Errorf("a build that ran the scenario must not read n/m: %+v", cells[1])
	}
}

func TestMatrixKeepsScenarioAndBuildOrderAndClasses(t *testing.T) {
	r := Report{Builds: []BuildReport{
		{Label: "main", Scenarios: []ScenarioReport{
			matrixScenario("z", "still broken", matrixDirtyShared, matrixCleanIso),
			matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso),
		}},
		{Label: "tip", Scenarios: []ScenarioReport{
			matrixScenario("a", "fixed", matrixCleanShared, matrixCleanIso),
			matrixScenario("z", "still broken", matrixDirtyShared, matrixCleanIso),
		}},
	}}

	rows := r.Matrix()

	if rows[0].Scenario != "z" || rows[1].Scenario != "a" {
		t.Errorf("rows = %q, %q, want baseline scenario order z, a", rows[0].Scenario, rows[1].Scenario)
	}
	if rows[0].Cells[0].Href != "main--z.html" || rows[0].Cells[1].Href != "tip--z.html" {
		t.Errorf("columns are not in build order: %+v", rows[0].Cells)
	}
	if rows[0].Cells[0].Class != "bad" || rows[0].Cells[1].Class != "known" {
		t.Errorf("z classes = %q, %q, want bad, known", rows[0].Cells[0].Class, rows[0].Cells[1].Class)
	}
	if rows[1].Cells[0].Class != "good" || rows[1].Cells[1].Class != "good" {
		t.Errorf("a classes = %q, %q, want good, good", rows[1].Cells[0].Class, rows[1].Cells[1].Class)
	}
}

func TestMatrixMissingCellsAreNotDamage(t *testing.T) {
	sc := ScenarioReport{Name: "a", Tip: "fixed"}
	r := Report{Builds: []BuildReport{{Label: "main", Scenarios: []ScenarioReport{sc}}}}

	cell := r.Matrix()[0].Cells[0]

	if cell.IsolatedAnomaly {
		t.Error("a missing isolated cell must not read as an isolated anomaly")
	}
	if cell.Class != "na" {
		t.Errorf("a missing shared cell class = %q, want na", cell.Class)
	}
}

func TestWriteHTMLReportRendersMatrixInsideAScrollContainer(t *testing.T) {
	dir := t.TempDir()

	if err := sampleReport().WriteHTMLReport(dir); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `<div class="scroll"><table class="matrix">`) {
		t.Error("matrix table is not wrapped in a scroll container")
	}
}

func TestWriteHTMLReportRendersASkippedScenarioWithItsReason(t *testing.T) {
	dir := t.TempDir()
	r := Report{Builds: []BuildReport{{Label: "main", Scenarios: []ScenarioReport{
		{Name: "a", Description: "d", Sessions: 2, Tip: "fixed", Skipped: "re-login is not neutral on this build: lost"},
	}}}}

	err := r.WriteHTMLReport(dir)

	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.html", pageName("main", "a")} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "re-login is not neutral on this build: lost") {
			t.Errorf("%s does not show the skip reason", name)
		}
	}
	index, _ := os.ReadFile(filepath.Join(dir, "index.html"))
	if strings.Contains(string(index), "2 &times; 0") {
		t.Error("index shows a trials count for a scenario that never ran")
	}
	page, _ := os.ReadFile(filepath.Join(dir, pageName("main", "a")))
	if strings.Contains(string(page), "Collision Rate") {
		t.Error("scenario page shows an empty cells table for a skipped scenario")
	}
}

func TestSummaryShowsWhySkippedScenarioWasSkipped(t *testing.T) {
	r := Report{Builds: []BuildReport{{Label: "main", Scenarios: []ScenarioReport{
		{Name: "a", Skipped: "re-login is not neutral on this build: lost"},
	}}}}

	got := r.Summary()

	if !strings.Contains(got, "skipped: re-login is not neutral on this build: lost") {
		t.Errorf("summary = %q, want the skip reason", got)
	}
}

func TestHealthSummaryFlagsSuspectWritersAndFailedCommands(t *testing.T) {
	r := Report{Builds: []BuildReport{{Label: "main", Health: BuildHealth{Audit: []AuditRow{
		{Command: "kafka cluster list", Changed: nil},
		{Command: "api-key use K --resource lkc-1", ExitCode: 1, Changed: []string{".confluent/config.json"}},
		{Command: "environment use env-1", Expected: true, Changed: []string{".confluent/config.json"}},
	}}}}}

	got := r.HealthSummary()

	for _, want := range []string{
		`build main: suspect "api-key use K --resource lkc-1" wrote .confluent/config.json`,
		`build main: "api-key use K --resource lkc-1" exit 1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("HealthSummary missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "environment use") || strings.Contains(got, "kafka cluster list") {
		t.Errorf("HealthSummary reported a clean or expected row:\n%s", got)
	}
}

func TestBuildHealthTableMarksFailedCommandsNeverAsBareNone(t *testing.T) {
	r := Report{Builds: []BuildReport{{Label: "main", Health: BuildHealth{Audit: []AuditRow{
		{Command: "kafka cluster describe", ExitCode: 1},
		{Command: "api-key list"},
	}, StaleCache: StaleCacheResult{Outcome: "wiped", Detail: "secret gone", Control: "survives"}}}}}
	dir := t.TempDir()

	if err := r.WriteHTMLReport(dir); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	if !strings.Contains(page, "exit 1: none") {
		t.Errorf("failed command not marked in Build health table:\n%s", page)
	}
	if !strings.Contains(page, "cannot show those writers") {
		t.Errorf("limit line missing")
	}
	if !strings.Contains(page, `<tr class="dirty"><td><code>kafka cluster describe</code>`) {
		t.Errorf("failed command that wrote nothing must render dirty:\n%s", page)
	}
	if !strings.Contains(page, `<tr class="clean"><td><code>api-key list</code>`) {
		t.Errorf("clean command must render clean:\n%s", page)
	}
	if !strings.Contains(page, "stale cluster cache: <b>wiped</b> (control: survives) (secret gone)") {
		t.Errorf("stale-cache outcome missing:\n%s", page)
	}
}

func renderIndex(t *testing.T, r Report) string {
	t.Helper()
	dir := t.TempDir()
	if err := r.WriteHTMLReport(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBuildHealthOmitsReloginFieldsWhenCalibrationDidNotRun(t *testing.T) {
	health := BuildHealth{}

	data, err := json.Marshal(health)

	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "relogin") {
		t.Errorf("uncalibrated health serialized relogin fields: %s", data)
	}
}

func TestBuildHealthReloginLine(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name   string
		health BuildHealth
		want   string
	}{
		{"not calibrated", BuildHealth{}, ""},
		{"neutral", BuildHealth{ReloginNeutral: &yes}, "re-login calibration: neutral"},
		{"not neutral", BuildHealth{ReloginNeutral: &no, ReloginDetail: "secret lost"}, "re-login calibration: not neutral (secret lost)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.health.ReloginLine()

			if got != tt.want {
				t.Errorf("ReloginLine() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIndexRendersCalibrationLineOnlyWhenCalibrated(t *testing.T) {
	no := false
	calibrated := Report{Builds: []BuildReport{{Label: "main", Health: BuildHealth{ReloginNeutral: &no, ReloginDetail: "secret lost"}}}}
	uncalibrated := Report{Builds: []BuildReport{{Label: "main"}}}

	withLine := renderIndex(t, calibrated)
	withoutLine := renderIndex(t, uncalibrated)

	if !strings.Contains(withLine, "re-login calibration: not neutral (secret lost)") {
		t.Errorf("calibration line missing:\n%s", withLine)
	}
	if strings.Contains(withoutLine, "re-login calibration") {
		t.Errorf("calibration line rendered without calibration:\n%s", withoutLine)
	}
}

func TestIndexOpensScenarioLessBuildsAndSkipsTheEmptyMatrix(t *testing.T) {
	healthOnly := Report{Builds: []BuildReport{{Label: "main", Health: BuildHealth{Audit: []AuditRow{{Command: "api-key list"}}}}}}
	full := sampleReport()

	healthPage := renderIndex(t, healthOnly)
	fullPage := renderIndex(t, full)

	if !strings.Contains(healthPage, `<details id="build-main" open>`) {
		t.Errorf("health-only build section should start open:\n%s", healthPage)
	}
	if strings.Contains(healthPage, `class="matrix"`) {
		t.Errorf("empty matrix rendered on the health page:\n%s", healthPage)
	}
	if strings.Contains(fullPage, " open>") || !strings.Contains(fullPage, `class="matrix"`) {
		t.Errorf("scenario report should keep collapsed builds and the matrix:\n%s", fullPage)
	}
}

func TestSummaryOmitsEmptySHAParens(t *testing.T) {
	r := Report{Builds: []BuildReport{{Label: "main"}, {Label: "tip", SHA: "abc123"}}}

	got := r.Summary()

	if strings.Contains(got, "()") {
		t.Errorf("summary has empty parens:\n%s", got)
	}
	if !strings.Contains(got, "build main\n") || !strings.Contains(got, "build tip (abc123)\n") {
		t.Errorf("summary = %q", got)
	}
}

func TestCombineStaleCache(t *testing.T) {
	tests := []struct {
		name    string
		aged    StaleCacheResult
		control StaleCacheResult
		want    StaleCacheResult
	}{
		{
			"control wiped",
			StaleCacheResult{Outcome: "wiped", Detail: "gone"},
			StaleCacheResult{Outcome: "wiped"},
			StaleCacheResult{Outcome: "error", Detail: "control wiped: not attributable to staleness", Control: "wiped"},
		},
		{
			"control error",
			StaleCacheResult{Outcome: "wiped", Detail: "gone"},
			StaleCacheResult{Outcome: "error", Detail: "login: boom"},
			StaleCacheResult{Outcome: "error", Detail: "control run failed: login: boom", Control: "error"},
		},
		{
			"control survives keeps the aged outcome",
			StaleCacheResult{Outcome: "wiped", Detail: "gone"},
			StaleCacheResult{Outcome: "survives"},
			StaleCacheResult{Outcome: "wiped", Detail: "gone", Control: "survives"},
		},
		{
			"aged error with control survives",
			StaleCacheResult{Outcome: "error", Detail: "probe unclassifiable"},
			StaleCacheResult{Outcome: "survives"},
			StaleCacheResult{Outcome: "error", Detail: "probe unclassifiable", Control: "survives"},
		},
		{
			"aging n/a with control survives",
			StaleCacheResult{Outcome: "aging n/a", Detail: "no last_update key"},
			StaleCacheResult{Outcome: "survives"},
			StaleCacheResult{Outcome: "aging n/a", Detail: "no last_update key", Control: "survives"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CombineStaleCache(tt.aged, tt.control)

			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestTipExpectationFromStringRoundTrips(t *testing.T) {
	tests := []struct {
		in   string
		want TipExpectation
	}{
		{TipUnmeasured.String(), TipUnmeasured},
		{TipFixed.String(), TipFixed},
		{TipStillBroken.String(), TipStillBroken},
		{"no-such-expectation", TipUnmeasured},
		{"", TipUnmeasured},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := tipExpectationFromString(tt.in)

			if got != tt.want {
				t.Errorf("tipExpectationFromString(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
