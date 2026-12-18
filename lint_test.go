package schema_test

import (
	"strings"
	"testing"

	"github.com/runway-templates/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func issuePaths(issues []schema.Issue) []string {
	out := make([]string, len(issues))
	for i, is := range issues {
		out[i] = is.Path
	}
	return out
}

func findIssue(t *testing.T, issues []schema.Issue, path string) *schema.Issue {
	t.Helper()
	for i := range issues {
		if issues[i].Path == path {
			return &issues[i]
		}
	}
	return nil
}

// Fixtures with valid SPDX identifiers must produce no metadata.license
// warning. Covers the bare-ID lookup path of go-spdx.
func TestLint_ValidSPDXLicenses(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"mariadb.yaml", "meilisearch.yaml", "mongodb.yaml", "valkey.yaml"} {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			assert.NotContains(t, issuePaths(schema.Lint(loadFixture(t, f))), "metadata.license")
		})
	}
}

// n8n.yaml ships with SustainableUse-1.0, which is not on the SPDX list
// but is on the local allowlist — so no warning. Same for "proprietary"
// and a case-insensitive variant.
func TestLint_AllowListedLicenses(t *testing.T) {
	t.Parallel()
	for _, lic := range []string{"SustainableUse-1.0", "proprietary", "Proprietary", "sustainableuse-1.0"} {
		t.Run(lic, func(t *testing.T) {
			t.Parallel()
			tmpl := loadFixture(t, "meilisearch.yaml")
			tmpl.Metadata.License = lic
			assert.NotContains(t, issuePaths(schema.Lint(tmpl)), "metadata.license")
		})
	}
}

// A license that is neither SPDX nor allowlisted still produces a warning.
func TestLint_UnknownLicenseWarns(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "meilisearch.yaml")
	tmpl.Metadata.License = "Made-Up-9.9"
	issues := schema.Lint(tmpl)
	var got *schema.Issue
	for i := range issues {
		if issues[i].Path == "metadata.license" {
			got = &issues[i]
		}
	}
	require.NotNil(t, got, "expected SPDX warning")
	assert.Equal(t, schema.SeverityWarning, got.Severity)
	assert.Contains(t, got.Message, "Made-Up-9.9")
}

// SPDX expressions ("A OR B") are accepted by go-spdx.
func TestLint_LicenseExpression(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "meilisearch.yaml")
	tmpl.Metadata.License = "Apache-2.0 OR MIT"
	assert.NotContains(t, issuePaths(schema.Lint(tmpl)), "metadata.license")
}

// An empty license is permitted by the schema and must not warn.
func TestLint_LicenseEmpty(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "meilisearch.yaml")
	tmpl.Metadata.License = ""
	assert.NotContains(t, issuePaths(schema.Lint(tmpl)), "metadata.license")
}

// LintFile is the file-based wrapper; smoke-test it once. n8n.yaml's
// license is allowlisted, so the file should produce no issues.
func TestLintFile_n8n(t *testing.T) {
	t.Parallel()
	issues, err := schema.LintFile(validFixture("n8n.yaml"))
	require.NoError(t, err)
	assert.Empty(t, issues)
}

// A service without minPlan produces a warning so template authors are
// nudged to declare what tier their service realistically needs.
func TestLint_MissingMinPlanWarns(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "valkey.yaml")
	tmpl.Services[0].MinPlan = ""
	issues := schema.Lint(tmpl)
	var got *schema.Issue
	for i := range issues {
		if issues[i].Path == "services[0].minPlan" {
			got = &issues[i]
		}
	}
	require.NotNil(t, got, "expected minPlan warning")
	assert.Equal(t, schema.SeverityWarning, got.Severity)
}

// Fixtures that already declare minPlan must not warn.
func TestLint_MinPlanDeclared(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"mariadb.yaml", "meilisearch.yaml", "mongodb.yaml", "valkey.yaml", "n8n.yaml"} {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			assert.NotContains(t, issuePaths(schema.Lint(loadFixture(t, f))), "services[0].minPlan")
		})
	}
}

// PORT is required for routable services and http healthchecks; an
// unrouted service without an http check may go without.
func TestLint_Port(t *testing.T) {
	t.Parallel()

	routeOff := false

	t.Run("routable without PORT errors", func(t *testing.T) {
		t.Parallel()
		tmpl := loadFixture(t, "valkey.yaml")
		delete(tmpl.Services[0].Env, "PORT")
		tmpl.Services[0].Settings = nil // route defaults to true
		got := findIssue(t, schema.Lint(tmpl), "services[0].env.PORT")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
	})

	t.Run("unrouted without PORT is fine", func(t *testing.T) {
		t.Parallel()
		tmpl := loadFixture(t, "valkey.yaml")
		delete(tmpl.Services[0].Env, "PORT")
		tmpl.Services[0].Settings = &schema.Settings{Route: &routeOff}
		tmpl.Services[0].Healthcheck = nil
		assert.NotContains(t, issuePaths(schema.Lint(tmpl)), "services[0].env.PORT")
	})

	t.Run("http healthcheck without PORT errors", func(t *testing.T) {
		t.Parallel()
		tmpl := loadFixture(t, "valkey.yaml")
		delete(tmpl.Services[0].Env, "PORT")
		tmpl.Services[0].Settings = &schema.Settings{Route: &routeOff}
		tmpl.Services[0].Healthcheck = &schema.Healthcheck{Type: "http", Path: "/healthz"}
		got := findIssue(t, schema.Lint(tmpl), "services[0].env.PORT")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
	})
}

// An input default must satisfy that input's own constraints. These are
// schema-valid documents, so only Lint can catch them — and the user who
// accepts the defaults is the one who hits the error.
func TestLint_Defaults(t *testing.T) {
	t.Parallel()

	t.Run("default outside enum errors", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, schema.ValidateFile(lintFixture("default-not-in-enum.yaml")))

		issues, err := schema.LintFile(lintFixture("default-not-in-enum.yaml"))
		require.NoError(t, err)
		got := findIssue(t, issues, "inputs.image_tag")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
		assert.Contains(t, got.Message, "must be one of")
	})

	t.Run("default failing pattern errors", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, schema.ValidateFile(lintFixture("default-fails-pattern.yaml")))

		issues, err := schema.LintFile(lintFixture("default-fails-pattern.yaml"))
		require.NoError(t, err)
		got := findIssue(t, issues, "inputs.database_name")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
		assert.Contains(t, got.Message, "must match pattern")
	})

	t.Run("integer default out of range errors", func(t *testing.T) {
		t.Parallel()
		maxPort := 65535
		tmpl := loadFixture(t, "valkey.yaml")
		tmpl.Inputs = map[string]schema.Input{
			"port": {Type: "integer", Default: 70000, Max: &maxPort},
		}
		got := findIssue(t, schema.Lint(tmpl), "inputs.port")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
	})

	// A required input with no default is how an author asks the user for a
	// value. Lint must not treat the absent default as a mistake.
	t.Run("required without default is clean", func(t *testing.T) {
		t.Parallel()
		tmpl := loadFixture(t, "valkey.yaml")
		tmpl.Inputs = map[string]schema.Input{
			"public_url": {Type: "string", Required: true},
		}
		assert.NotContains(t, issuePaths(schema.Lint(tmpl)), "inputs.public_url")
	})

	// Every shipped fixture must have defaults that actually work.
	t.Run("fixtures have valid defaults", func(t *testing.T) {
		t.Parallel()
		for _, f := range yamlFiles(t, validFixturesDir) {
			t.Run(f, func(t *testing.T) {
				t.Parallel()
				for _, is := range schema.Lint(loadFixture(t, f)) {
					assert.NotContains(t, is.Path, "inputs.", "bad default: %s", is)
				}
			})
		}
	})
}

// Every value named in 'upgrades' must be an enum option, and a value must
// not list itself.
func TestLint_Upgrades(t *testing.T) {
	t.Parallel()

	t.Run("values outside enum and self reference error", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, schema.ValidateFile(lintFixture("upgrades-not-in-enum.yaml")))

		issues, err := schema.LintFile(lintFixture("upgrades-not-in-enum.yaml"))
		require.NoError(t, err)

		for path, message := range map[string]string{
			"inputs.image_tag.upgrades.6.0": `"6.0" is not one of the enum options`,
			"inputs.image_tag.upgrades.7.0": `target "9.0" is not one of the enum options`,
			"inputs.image_tag.upgrades.8.0": `"8.0" lists itself`,
		} {
			got := findIssue(t, issues, path)
			require.NotNil(t, got, path)
			assert.Equal(t, schema.SeverityError, got.Severity)
			assert.Equal(t, message, got.Message)
		}
	})

	t.Run("valid upgrades are clean", func(t *testing.T) {
		t.Parallel()
		for _, is := range schema.Lint(loadFixture(t, "mongodb.yaml")) {
			assert.NotContains(t, is.Path, ".upgrades.", "unexpected: %s", is)
		}
	})
}

// Connection inputs must fit the value the UI fills in, and each part of
// the URL goes to one input per category.
func TestLint_Connections(t *testing.T) {
	t.Parallel()

	t.Run("duplicate field errors", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, schema.ValidateFile(lintFixture("connection-duplicate-field.yaml")))

		issues, err := schema.LintFile(lintFixture("connection-duplicate-field.yaml"))
		require.NoError(t, err)
		got := findIssue(t, issues, "inputs.db_host_again")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
		assert.Contains(t, got.Message, "already taken by input db_host")
	})

	t.Run("full URL in integer input errors", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, schema.ValidateFile(lintFixture("connection-wrong-type.yaml")))

		issues, err := schema.LintFile(lintFixture("connection-wrong-type.yaml"))
		require.NoError(t, err)
		got := findIssue(t, issues, "inputs.database_url")
		require.NotNil(t, got)
		assert.Equal(t, schema.SeverityError, got.Severity)
		assert.Contains(t, got.Message, "needs type string")
	})

	cases := []struct {
		name   string
		inputs map[string]schema.Input
		bad    []string
	}{
		{
			name: "full URL and fields side by side",
			inputs: map[string]schema.Input{
				"db_url":  {Type: "string", Category: "postgres-connection"},
				"db_host": {Type: "string", Category: "postgres-connection", Field: "host"},
				"db_port": {Type: "integer", Category: "postgres-connection", Field: "port"},
			},
		},
		{
			name: "same field in different categories",
			inputs: map[string]schema.Input{
				"db_host":    {Type: "string", Category: "postgres-connection", Field: "host"},
				"cache_host": {Type: "string", Category: "cache-connection", Field: "host"},
			},
		},
		{
			name: "two full URLs in one category",
			inputs: map[string]schema.Input{
				"a_url": {Type: "string", Category: "s3-connection"},
				"b_url": {Type: "string", Category: "s3-connection"},
			},
			bad: []string{"inputs.b_url"},
		},
		{
			name: "integer field other than port",
			inputs: map[string]schema.Input{
				"db_user": {Type: "integer", Category: "postgres-connection", Field: "user"},
			},
			bad: []string{"inputs.db_user"},
		},
		{
			name: "boolean connection input",
			inputs: map[string]schema.Input{
				"db_tls": {Type: "boolean", Category: "postgres-connection", Field: "port"},
			},
			bad: []string{"inputs.db_tls"},
		},
		{
			name: "other categories are not checked",
			inputs: map[string]schema.Input{
				"a": {Type: "integer", Category: "smtp-credentials"},
				"b": {Type: "integer", Category: "smtp-credentials"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpl := loadFixture(t, "valkey.yaml")
			tmpl.Inputs = tc.inputs
			var got []string
			for _, is := range schema.Lint(tmpl) {
				if _, ok := tc.inputs[strings.TrimPrefix(is.Path, "inputs.")]; ok {
					got = append(got, is.Path)
				}
			}
			assert.ElementsMatch(t, tc.bad, got)
		})
	}
}
