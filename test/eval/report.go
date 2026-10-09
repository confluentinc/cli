//go:build eval

package eval

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type CellReport struct {
	Name    string        `json:"name"` // "shared" | "isolated"
	Metrics CellMetrics   `json:"metrics"`
	Trials  []TrialResult `json:"trials"`
}

type ScenarioReport struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Sessions    int          `json:"sessions"`
	Trials      int          `json:"trials"`
	Tip         string       `json:"tip"`
	Cells       []CellReport `json:"cells"`
	// Skipped is why the scenario was not run on this build; empty means it ran.
	Skipped string `json:"skipped,omitempty"`
}

// BuildHealth records calibration results that decide which scenarios are meaningful on a build.
type BuildHealth struct {
	// ReloginNeutral is nil when calibration did not run (the health-only report).
	ReloginNeutral *bool  `json:"relogin_neutral,omitempty"`
	ReloginDetail  string `json:"relogin_detail,omitempty"`
	// Audit lists which files each read-style command wrote; empty when TestStateChecks did not run.
	Audit []AuditRow `json:"audit"`
	// StaleCache is whether a stored cluster secret survives a stale-cache refresh; zero when
	// TestStateChecks did not run.
	StaleCache StaleCacheResult `json:"stale_cache"`
}

// ReloginLine is the one-line calibration verdict for the report, empty when calibration did not run.
func (h BuildHealth) ReloginLine() string {
	if h.ReloginNeutral == nil {
		return ""
	}
	if *h.ReloginNeutral {
		return "re-login calibration: neutral"
	}
	if h.ReloginDetail == "" {
		return "re-login calibration: not neutral"
	}
	return "re-login calibration: not neutral (" + h.ReloginDetail + ")"
}

// StaleCacheResult is one build's outcome: "survives", "wiped", "aging n/a", or "error". Control
// is the same steps without aging, so a wipe can be attributed to staleness.
type StaleCacheResult struct {
	Outcome string `json:"outcome"`
	Detail  string `json:"detail"`
	Control string `json:"control"`
}

// CombineStaleCache joins the aged run with its no-aging control; a control that did not survive
// means the aged outcome cannot be blamed on staleness.
func CombineStaleCache(aged, control StaleCacheResult) StaleCacheResult {
	if control.Outcome != "survives" {
		detail := fmt.Sprintf("control %s: not attributable to staleness", control.Outcome)
		if control.Outcome == "error" {
			detail = "control run failed: " + control.Detail
		}
		return StaleCacheResult{Outcome: "error", Detail: detail, Control: control.Outcome}
	}
	aged.Control = control.Outcome
	return aged
}

// AuditRow is one audited command; ExitCode keeps a failed command from reading as a clean one
// that measured nothing.
type AuditRow struct {
	Command  string   `json:"command"`
	Expected bool     `json:"expected"`
	ExitCode int      `json:"exit_code"`
	Changed  []string `json:"changed"`
}

// auditKind labels a row as a command meant to write state or a read-style suspect.
func auditKind(r AuditRow) string {
	if r.Expected {
		return "expected writer"
	}
	return "suspect"
}

// auditWrote renders the files a command wrote, with a failed command marked so it never reads
// as a clean "none".
func auditWrote(r AuditRow) string {
	files := "none"
	if len(r.Changed) > 0 {
		files = strings.Join(r.Changed, ", ")
	}
	if r.ExitCode != 0 {
		return fmt.Sprintf("exit %d: %s", r.ExitCode, files)
	}
	return files
}

// auditBad reports a suspect that wrote state.
func auditBad(r AuditRow) bool {
	return !r.Expected && len(r.Changed) > 0
}

// HealthSummary lists, per build, every suspect that wrote files and every command that failed.
func (r Report) HealthSummary() string {
	var b strings.Builder
	for _, br := range r.Builds {
		for _, row := range br.Health.Audit {
			if auditBad(row) {
				fmt.Fprintf(&b, "build %s: suspect %q wrote %s\n", br.Label, row.Command, strings.Join(row.Changed, ", "))
			}
			if row.ExitCode != 0 {
				fmt.Fprintf(&b, "build %s: %q exit %d (measured a failed run)\n", br.Label, row.Command, row.ExitCode)
			}
		}
	}
	return b.String()
}

type BuildReport struct {
	Label     string           `json:"label"`
	Ref       string           `json:"ref,omitempty"`
	SHA       string           `json:"sha,omitempty"`
	Scenarios []ScenarioReport `json:"scenarios"`
	Health    BuildHealth      `json:"health"`
}

type Report struct {
	GeneratedAt string        `json:"generated_at"` // RFC3339
	Builds      []BuildReport `json:"builds"`
}

// pageName is the drill-down filename for one scenario of one build.
func pageName(build, scenario string) string {
	return slugify(build) + "--" + slugify(scenario) + ".html"
}

func (r Report) WriteJSON(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

//go:embed templates/*.tmpl
var templatesFS embed.FS

// reportTemplates is parsed once at package init from the committed template set. A malformed or
// misnamed .tmpl file surfaces immediately (panic on import) rather than silently rendering a blank page.
var reportTemplates = template.Must(template.New("report").Funcs(template.FuncMap{
	"pct":             formatPercent,
	"rate":            formatRate,
	"cellClean":       cellIsClean,
	"verdictClass":    verdictBadgeClass,
	"tally":           tallyVerdicts,
	"sessionRowClass": sessionRowClass,
	"slugify":         slugify,
	"codeify":         codeify,
	"cleanRuns":       cleanRuns,
	"sharedDamage":    sharedDamage,
	"cellByName":      cellByName,
	"pageName":        pageName,
	"auditKind":       auditKind,
	"auditWrote":      auditWrote,
	"auditBad":        auditBad,
}).ParseFS(templatesFS, "templates/*.tmpl"))

// scenarioPage is the data a scenario page renders from: the scenario itself plus the build it ran
// on and the report timestamp that the shared header on every page shows.
type scenarioPage struct {
	ScenarioReport
	Build       BuildReport
	GeneratedAt string
}

// WriteHTMLReport renders the multi-page report into dir: an index.html linking to one
// `pageName` page per build and scenario.
func (r Report) WriteHTMLReport(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := reportTemplates.ExecuteTemplate(&buf, "index", r); err != nil {
		return fmt.Errorf("render index: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), buf.Bytes(), 0o644); err != nil {
		return err
	}

	for _, b := range r.Builds {
		for _, sc := range b.Scenarios {
			buf.Reset()
			page := scenarioPage{ScenarioReport: sc, Build: b, GeneratedAt: r.GeneratedAt}
			if err := reportTemplates.ExecuteTemplate(&buf, "scenario", page); err != nil {
				return fmt.Errorf("render scenario %q of build %q: %w", sc.Name, b.Label, err)
			}
			path := filepath.Join(dir, pageName(b.Label, sc.Name))
			if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// Summary renders a short human-readable rollup for stdout/test logs.
func (r Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "eval report (generated %s)\n", r.GeneratedAt)
	for _, br := range r.Builds {
		if br.SHA == "" {
			fmt.Fprintf(&b, "build %s\n", br.Label)
		} else {
			fmt.Fprintf(&b, "build %s (%s)\n", br.Label, br.SHA)
		}
		for _, sc := range br.Scenarios {
			fmt.Fprintf(&b, "scenario: %s\n", sc.Name)
			if sc.Skipped != "" {
				fmt.Fprintf(&b, "  skipped: %s\n", sc.Skipped)
				continue
			}
			for _, c := range sc.Cells {
				fmt.Fprintf(&b, "  %-9s trials=%d collision_rate=%.3f corruption_rate=%.3f error_rate=%.3f pass^k=%.3f\n",
					c.Name, c.Metrics.Trials, c.Metrics.CollisionRate, c.Metrics.CorruptionRate, c.Metrics.ErrorRate, c.Metrics.PassCaretK)
			}
		}
	}
	return b.String()
}

func formatPercent(f float64) string {
	return fmt.Sprintf("%.1f%%", f*100)
}

func formatRate(f float64) string {
	return fmt.Sprintf("%.3f", f)
}

// cellIsClean reports whether a cell's metrics show no damage at all - the green/red split in the
// HTML summary tables.
func cellIsClean(m CellMetrics) bool {
	return m.CollisionRate == 0 && m.CorruptionRate == 0 && m.ErrorRate == 0 && m.PassCaretK == 1.0
}

// sessionRowClass tints a session's row in the drill-down table so a scan of a collapsed trial's
// table still shows which sessions failed without reading the verdict column.
func sessionRowClass(v Verdict) string {
	if v == VerdictOK {
		return "clean"
	}
	return "dirty"
}

func verdictBadgeClass(v Verdict) string {
	switch v {
	case VerdictOK:
		return "badge-ok"
	case VerdictCollision:
		return "badge-collision"
	case VerdictCorruption:
		return "badge-corruption"
	default:
		return "badge-error"
	}
}

// tallyVerdicts summarizes a trial's sessions as a one-line verdict count for its <summary>.
func tallyVerdicts(sessions []SessionOutcome) string {
	counts := map[Verdict]int{}
	for _, s := range sessions {
		counts[s.Verdict]++
	}
	return fmt.Sprintf("%d ok, %d collision, %d corruption, %d error",
		counts[VerdictOK], counts[VerdictCollision], counts[VerdictCorruption], counts[VerdictError])
}

var slugNonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// slugify turns a scenario name into a filename-safe slug: lowercase, non-alphanumeric runs
// collapsed to a single "-", with leading/trailing "-" trimmed.
func slugify(s string) string {
	s = strings.ToLower(s)
	s = slugNonAlnum.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

var backtickSpan = regexp.MustCompile("`([^`]+)`")

// codeify HTML-escapes s and then renders balanced backtick-delimited spans as <code>...</code>.
// Escaping runs first so the span contents are already safe, and an unbalanced/leftover backtick is
// left as a literal character rather than eating the rest of the string.
func codeify(s string) template.HTML {
	escaped := template.HTMLEscapeString(s)
	rendered := backtickSpan.ReplaceAllStringFunc(escaped, func(span string) string {
		inner := span[1 : len(span)-1]
		return "<code>" + inner + "</code>"
	})
	return template.HTML(rendered)
}

// cleanRuns reports a cell's trials as "N / total", where N is the count that graded AllPassed
// (i.e. pass^k's numerator) - the plain-language framing the index page leads with.
func cleanRuns(c CellReport) string {
	total := len(c.Trials)
	clean := 0
	for _, t := range c.Trials {
		if t.AllPassed {
			clean++
		}
	}
	return fmt.Sprintf("%d / %d", clean, total)
}

// sharedDamage summarizes a cell's non-zero rates as plain text, e.g. "50.0% collision, 20.0%
// corruption", or "none" if the cell shows no damage at all.
func sharedDamage(c CellReport) string {
	var parts []string
	if c.Metrics.CollisionRate > 0 {
		parts = append(parts, formatPercent(c.Metrics.CollisionRate)+" collision")
	}
	if c.Metrics.CorruptionRate > 0 {
		parts = append(parts, formatPercent(c.Metrics.CorruptionRate)+" corruption")
	}
	if c.Metrics.ErrorRate > 0 {
		parts = append(parts, formatPercent(c.Metrics.ErrorRate)+" error")
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// cellByName finds a cell by name, returning the zero value (no panic) if absent. On the index page
// that renders as a "0 / 0" dirty row (cleanRuns -> "0 / 0"; cellClean -> false, since PassCaretK
// 0 != 1.0) rather than a blank one - a known limitation of the current shared/isolated-only index.
// Generalizing the index to render cells by iteration is deferred until the build dimension can
// introduce cells beyond shared/isolated.
func cellByName(cells []CellReport, name string) CellReport {
	c, _ := findCell(cells, name)
	return c
}

// findCell reports whether the named cell exists, so a missing cell is not mistaken for damage.
func findCell(cells []CellReport, name string) (CellReport, bool) {
	for _, c := range cells {
		if c.Name == name {
			return c, true
		}
	}
	return CellReport{}, false
}

// MatrixCell is one scenario-by-build cell of the comparison matrix.
type MatrixCell struct {
	Text            string
	Class           string // good | bad | known | warn | na
	Badge           string
	Title           string
	Href            string
	IsolatedAnomaly bool
}

// MatrixRow is one scenario across all builds, in build order.
type MatrixRow struct {
	Scenario string
	Tip      string
	Cells    []MatrixCell
}

// Matrix lays out scenario rows by build columns from the shared cells. Only the tip column carries
// an expectation badge, so a red cell's meaning is never left to color alone.
func (r Report) Matrix() []MatrixRow {
	if len(r.Builds) == 0 {
		return nil
	}
	_, tip := EndpointRoles(len(r.Builds))
	var rows []MatrixRow
	for _, first := range r.Builds[0].Scenarios {
		row := MatrixRow{Scenario: first.Name, Tip: first.Tip}
		for bi, b := range r.Builds {
			sc, ok := findScenario(b, first.Name)
			if !ok {
				row.Cells = append(row.Cells, MatrixCell{Text: "n/m", Class: "na", Title: "not run on this build"})
				continue
			}
			if sc.Skipped != "" {
				row.Cells = append(row.Cells, MatrixCell{Text: "n/m", Class: "na", Title: sc.Skipped})
				continue
			}
			row.Cells = append(row.Cells, matrixCell(b.Label, sc, bi == tip))
		}
		rows = append(rows, row)
	}
	return rows
}

const (
	errorsOnlyBadge = "errors only"
	errorsOnlyTitle = "no collision/corruption observed; harness or build fault"
)

// errorsOnly is a damaged cell with no collision or corruption, so the damage is a harness or build
// fault rather than demonstrated crosstalk.
func errorsOnly(m CellMetrics) bool {
	return m.ErrorRate > 0 && m.CollisionRate == 0 && m.CorruptionRate == 0
}

func matrixCell(build string, sc ScenarioReport, isTip bool) MatrixCell {
	cell := MatrixCell{Href: pageName(build, sc.Name)}
	if isolated, ok := findCell(sc.Cells, "isolated"); ok {
		cell.IsolatedAnomaly = !cellIsClean(isolated.Metrics)
	}
	shared, ok := findCell(sc.Cells, "shared")
	if !ok {
		cell.Text, cell.Class, cell.Title = "n/m", "na", "no shared cell recorded"
		return cell
	}
	cell.Text = cleanRuns(shared)
	switch {
	case cellIsClean(shared.Metrics):
		cell.Class = "good"
	case errorsOnly(shared.Metrics):
		cell.Class, cell.Badge, cell.Title = "warn", errorsOnlyBadge, errorsOnlyTitle
	default:
		cell.Class, cell.Title = "bad", sharedDamage(shared)
	}
	if !isTip {
		return cell
	}
	// the badge reuses the harness assertion so the report never disagrees with a failed run
	expectation := tipExpectationFromString(sc.Tip)
	met := len(AssertTip(expectation, shared.Metrics)) == 0
	switch expectation {
	case TipFixed:
		if !met {
			cell.Class, cell.Badge, cell.Title = "bad", "REGRESSION", "expected fixed on the tip"
		}
	case TipStillBroken:
		if met {
			cell.Class, cell.Badge, cell.Title = "known", "known", "expected: only isolation fixes this"
		} else if !errorsOnly(shared.Metrics) {
			cell.Class, cell.Badge, cell.Title = "warn", "unexpected pass", "expected still broken; update the expectation"
		}
	default:
		cell.Class, cell.Badge, cell.Title = "na", "no expectation", "report-only until measured"
	}
	return cell
}

func findScenario(b BuildReport, name string) (ScenarioReport, bool) {
	for _, sc := range b.Scenarios {
		if sc.Name == name {
			return sc, true
		}
	}
	return ScenarioReport{}, false
}

// tipExpectationFromString maps the serialized `ScenarioReport.Tip` back to its enum; anything
// unrecognized is report-only.
func tipExpectationFromString(s string) TipExpectation {
	for _, e := range []TipExpectation{TipFixed, TipStillBroken} {
		if e.String() == s {
			return e
		}
	}
	return TipUnmeasured
}
