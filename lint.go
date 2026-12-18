package schema

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/github/go-spdx/v2/spdxexp"
)

// Severity classifies a lint Issue. The lint pass currently emits only
// warnings — none of the checks are universally required by the schema —
// but the type is exposed so callers can filter or upgrade severities.
type Severity int

// Severity levels for lint issues.
const (
	SeverityWarning Severity = iota
	SeverityError
)

func (s Severity) String() string {
	if s == SeverityError {
		return "error"
	}
	return "warning"
}

// Issue is one finding from Lint. Path uses dotted notation with array
// indices, e.g. "services[0].image" or "metadata.license".
type Issue struct {
	Path     string
	Message  string
	Severity Severity
}

func (i Issue) String() string {
	return fmt.Sprintf("%s: %s: %s", i.Severity, i.Path, i.Message)
}

// licenseAllowList accepts identifiers that are not on the SPDX list but
// are common enough in the template ecosystem to recognize. "proprietary"
// is the catch-all for closed-source upstreams. Lookup is case-insensitive.
var licenseAllowList = map[string]struct{}{
	"proprietary":        {},
	"sustainableuse-1.0": {},
}

// Lint runs semantic checks against a decoded Template that the JSON Schema
// cannot express: interpolation reference checks (errors, see
// docs/interpolation/interpolation.md) plus SPDX license and minPlan checks (warnings).
// It returns all issues found; an empty slice means clean. Callers decide
// whether to treat warnings as fatal — errors always are.
func Lint(t *Template) []Issue {
	if t == nil {
		return nil
	}
	var issues []Issue
	issues = append(issues, lintRefs(t)...)
	issues = append(issues, lintLicense(t)...)
	issues = append(issues, lintMinPlan(t)...)
	issues = append(issues, lintPort(t)...)
	issues = append(issues, lintDefaults(t)...)
	issues = append(issues, lintUpgrades(t)...)
	issues = append(issues, lintConnections(t)...)
	return issues
}

// connectionCategories can be filled from a Runway service. The UI fills
// each input of such a category with the service's URL or a part of it.
var connectionCategories = map[string]struct{}{
	"postgres-connection": {},
	"cache-connection":    {},
	"s3-connection":       {},
}

// lintConnections checks inputs of a connection category: the input type
// must fit the value the UI fills in, and each part of the URL goes to one
// input only.
func lintConnections(t *Template) []Issue {
	var issues []Issue
	errf := func(name, format string, args ...any) {
		issues = append(issues, Issue{
			Path:     "inputs." + name,
			Message:  fmt.Sprintf(format, args...),
			Severity: SeverityError,
		})
	}

	// category -> field -> input name; "" is the full URL
	seen := map[string]map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(t.Inputs)) {
		in := t.Inputs[name]
		if _, ok := connectionCategories[in.Category]; !ok {
			continue
		}

		if !connectionTypeOK(in) {
			errf(name, "%s needs type string (or integer for field port), got %s", fieldLabel(in.Field), in.Type)
		}

		if seen[in.Category] == nil {
			seen[in.Category] = map[string]string{}
		}
		if other, ok := seen[in.Category][in.Field]; ok {
			errf(name, "%s of %s is already taken by input %s", fieldLabel(in.Field), in.Category, other)
			continue
		}
		seen[in.Category][in.Field] = name
	}
	return issues
}

func connectionTypeOK(in Input) bool {
	if in.Type == "string" {
		return true
	}
	return in.Field == "port" && in.Type == "integer"
}

func fieldLabel(field string) string {
	if field == "" {
		return "the full URL"
	}
	return "field " + field
}

// lintDefaults checks each input's default against that input's own
// constraints. A bad default only surfaces at deploy time, for the user who
// accepts it.
//
// Inputs without a default are skipped: a required input with no default is
// how an author asks the user for a value.
func lintDefaults(t *Template) []Issue {
	var issues []Issue
	for _, name := range slices.Sorted(maps.Keys(t.Inputs)) {
		in := t.Inputs[name]
		if in.Default == nil {
			continue
		}
		one := &Template{Inputs: map[string]Input{name: in}}
		_, found := ValidateInputs(one, nil)
		issues = append(issues, found...)
	}
	return issues
}

// lintUpgrades checks that every value named in an input's upgrades is one
// of its enum options, and that no value lists itself.
func lintUpgrades(t *Template) []Issue {
	var issues []Issue
	for _, name := range slices.Sorted(maps.Keys(t.Inputs)) {
		in := t.Inputs[name]
		for _, from := range slices.Sorted(maps.Keys(in.Upgrades)) {
			for _, message := range upgradeProblems(in, from) {
				issues = append(issues, Issue{
					Path:     fmt.Sprintf("inputs.%s.upgrades.%s", name, from),
					Message:  message,
					Severity: SeverityError,
				})
			}
		}
	}
	return issues
}

// upgradeProblems returns what is wrong with one entry of in.Upgrades.
func upgradeProblems(in Input, from string) []string {
	var problems []string
	if !enumContains(in.Enum, from) {
		problems = append(problems, fmt.Sprintf("%q is not one of the enum options", from))
	}
	for _, to := range in.Upgrades[from] {
		switch {
		case to == from:
			problems = append(problems, fmt.Sprintf("%q lists itself", from))
		case !enumContains(in.Enum, to):
			problems = append(problems, fmt.Sprintf("target %q is not one of the enum options", to))
		default:
		}
	}
	return problems
}

// LintFile decodes the template at path and returns its lint issues. It
// does not run schema validation; pair it with ValidateFile when both
// passes are needed.
func LintFile(path string) ([]Issue, error) {
	t, err := DecodeFile(path)
	if err != nil {
		return nil, err
	}
	return Lint(t), nil
}

// lintPort enforces when a service must declare env.PORT: a routable
// service needs it for its public route, and an http healthcheck has
// nothing to probe without it.
//
// An unrouted service without an http healthcheck may omit it — inside
// the cluster, clients reach the app directly and Runway skips the
// default TCP probe.
func lintPort(t *Template) []Issue {
	var issues []Issue
	for i, s := range t.Services {
		if _, ok := s.Env["PORT"]; ok {
			continue
		}
		path := fmt.Sprintf("services[%d].env.PORT", i)
		if s.Settings == nil || s.Settings.Route == nil || *s.Settings.Route {
			issues = append(issues, Issue{
				Path:     path,
				Message:  "a routable service must declare env.PORT (or set settings.route: false)",
				Severity: SeverityError,
			})
			continue
		}
		if s.Healthcheck != nil && s.Healthcheck.Type == "http" {
			issues = append(issues, Issue{
				Path:     path,
				Message:  "an http healthcheck needs env.PORT",
				Severity: SeverityError,
			})
		}
	}
	return issues
}

func lintMinPlan(t *Template) []Issue {
	var issues []Issue
	for i, s := range t.Services {
		if strings.TrimSpace(s.MinPlan) == "" {
			issues = append(issues, Issue{
				Path: fmt.Sprintf("services[%d].minPlan", i),
				Message: "no minPlan declared; the platform will assume the cheapest plan that fits, " +
					"which may surprise users on free or dev tiers",
				Severity: SeverityWarning,
			})
		}
	}
	return issues
}

func lintLicense(t *Template) []Issue {
	lic := strings.TrimSpace(t.Metadata.License)
	if lic == "" {
		return nil
	}
	if _, ok := licenseAllowList[strings.ToLower(lic)]; ok {
		return nil
	}
	ok, invalid := spdxexp.ValidateLicenses([]string{lic})
	if ok {
		return nil
	}
	return []Issue{{
		Path:     "metadata.license",
		Message:  fmt.Sprintf("not a recognized SPDX identifier or expression: %s", strings.Join(invalid, ", ")),
		Severity: SeverityWarning,
	}}
}
