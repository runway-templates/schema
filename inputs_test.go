package schema_test

import (
	"testing"

	"github.com/runway-templates/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func inputIssuePaths(issues []schema.Issue) []string {
	out := make([]string, len(issues))
	for i, is := range issues {
		out[i] = is.Path
	}
	return out
}

// valkey declares no required inputs, so an empty value set is valid and
// the defaults come back normalized.
func TestValidateInputs_DefaultsFilled(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "valkey.yaml")
	values, issues := schema.ValidateInputs(tmpl, nil)
	assert.Empty(t, issues)
	assert.Equal(t, "9.0.3-alpine", values["image_tag"])
	assert.Equal(t, "noeviction", values["maxmemory_policy"])
}

func TestValidateInputs_RequiredMissing(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "n8n.yaml")
	_, issues := schema.ValidateInputs(tmpl, map[string]any{})
	paths := inputIssuePaths(issues)
	assert.Contains(t, paths, "inputs.public_url")
	assert.Contains(t, paths, "inputs.postgres_host")
	assert.Contains(t, paths, "inputs.redis_password")
	// Optional inputs with defaults must not be reported.
	assert.NotContains(t, paths, "inputs.image_tag")
	assert.NotContains(t, paths, "inputs.postgres_port")
}

func TestValidateInputs_ValidSet(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "n8n.yaml")
	values, issues := schema.ValidateInputs(tmpl, map[string]any{
		"public_url":        "https://n8n.example.com",
		"postgres_host":     "db.internal",
		"postgres_database": "n8n",
		"postgres_user":     "n8n",
		"postgres_password": "hunter2hunter2",
		"redis_host":        "valkey.internal",
		"redis_password":    "hunter2hunter2",
		// JSON decoding hands integers over as float64.
		"postgres_port": float64(5433),
	})
	require.Empty(t, issues)
	assert.Equal(t, int64(5433), values["postgres_port"])
	assert.Equal(t, int64(6379), values["redis_port"], "default filled and normalized")
	assert.Equal(t, "https://n8n.example.com", values["public_url"])
}

func TestValidateInputs_UnknownKey(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "valkey.yaml")
	_, issues := schema.ValidateInputs(tmpl, map[string]any{"nope": "x"})
	require.Len(t, issues, 1)
	assert.Equal(t, "inputs.nope", issues[0].Path)
	assert.Contains(t, issues[0].Message, "not a declared input")
}

func TestValidateInputs_WrongTypes(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "n8n.yaml")
	for name, tc := range map[string]struct {
		key   string
		value any
	}{
		"bool for string":                {"postgres_host", true},
		"non-numeric string for integer": {"postgres_port", "abc"},
		"fractional string for integer":  {"postgres_port", "54.32"},
		"fractional for int":             {"postgres_port", 54.32},
		"integer for string":             {"postgres_user", 42},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, issues := schema.ValidateInputs(tmpl, map[string]any{tc.key: tc.value})
			assert.Contains(t, inputIssuePaths(issues), "inputs."+tc.key)
		})
	}
}

// Clients that only know strings (CLI, forms) send typed inputs as text.
func TestValidateInputs_StringForms(t *testing.T) {
	t.Parallel()
	tmpl := &schema.Template{
		Inputs: map[string]schema.Input{
			"port":  {Type: "integer"},
			"debug": {Type: "boolean"},
			"tag":   {Type: "string"},
		},
	}

	values, issues := schema.ValidateInputs(tmpl, map[string]any{
		"port":  "5432",
		"debug": "false",
		"tag":   "8.0",
	})
	require.Empty(t, issues)
	assert.Equal(t, int64(5432), values["port"])
	assert.Equal(t, false, values["debug"])
	assert.Equal(t, "8.0", values["tag"], "strings stay as they are")

	for _, bad := range []any{"yes", "1", "TRUE", "", []any{true}, map[string]any{"a": true}} {
		_, issues := schema.ValidateInputs(tmpl, map[string]any{"debug": bad})
		assert.Contains(t, inputIssuePaths(issues), "inputs.debug", "%v", bad)
	}
}

func TestValidateInputs_IntegerBounds(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "n8n.yaml")
	_, issues := schema.ValidateInputs(tmpl, map[string]any{"postgres_port": 70000})
	assert.Contains(t, inputIssuePaths(issues), "inputs.postgres_port")

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"postgres_port": 0})
	assert.Contains(t, inputIssuePaths(issues), "inputs.postgres_port")

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"postgres_port": "70000"})
	assert.Contains(t, inputIssuePaths(issues), "inputs.postgres_port", "bounds apply to the string form too")
}

func TestValidateInputs_Pattern(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "n8n.yaml")
	_, issues := schema.ValidateInputs(tmpl, map[string]any{"public_url": "http://insecure.example.com"})
	require.Contains(t, inputIssuePaths(issues), "inputs.public_url")
}

func TestValidateInputs_Enum(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "valkey.yaml")
	_, issues := schema.ValidateInputs(tmpl, map[string]any{"maxmemory_policy": "delete-everything"})
	require.Len(t, issues, 1)
	assert.Equal(t, "inputs.maxmemory_policy", issues[0].Path)
	assert.Contains(t, issues[0].Message, "must be one of")

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"maxmemory_policy": "allkeys-lru"})
	assert.Empty(t, issues)
}

// required: true wins over a declared default: the user must still provide
// a value.
func TestValidateInputs_RequiredWithDefault(t *testing.T) {
	t.Parallel()
	tmpl := &schema.Template{
		Inputs: map[string]schema.Input{
			"region": {Type: "string", Default: "eu-central", Required: true},
		},
	}
	_, issues := schema.ValidateInputs(tmpl, nil)
	require.Len(t, issues, 1)
	assert.Contains(t, issues[0].Message, "required input missing")
}

func TestValidateInputs_BooleanAndLengths(t *testing.T) {
	t.Parallel()
	three, ten := 3, 10
	tmpl := &schema.Template{
		Inputs: map[string]schema.Input{
			"debug": {Type: "boolean", Default: false},
			"name":  {Type: "string", MinLength: &three, MaxLength: &ten},
		},
	}
	values, issues := schema.ValidateInputs(tmpl, map[string]any{"name": "abcd"})
	require.Empty(t, issues)
	assert.Equal(t, false, values["debug"])
	assert.Equal(t, "abcd", values["name"])

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"name": "ab"})
	assert.Contains(t, inputIssuePaths(issues), "inputs.name")

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"name": "abcdefghijk"})
	assert.Contains(t, inputIssuePaths(issues), "inputs.name")

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"debug": "yes"})
	assert.Contains(t, inputIssuePaths(issues), "inputs.debug")
}

func TestValidateInputs_IntegerEnum(t *testing.T) {
	t.Parallel()
	tmpl := &schema.Template{
		Inputs: map[string]schema.Input{
			// Decoded templates carry enum numbers as float64; the check
			// must still match int64 values against them.
			"replicas": {Type: "integer", Enum: []any{float64(1), float64(3), float64(5)}},
		},
	}
	values, issues := schema.ValidateInputs(tmpl, map[string]any{"replicas": 3})
	require.Empty(t, issues)
	assert.Equal(t, int64(3), values["replicas"])

	_, issues = schema.ValidateInputs(tmpl, map[string]any{"replicas": 2})
	assert.Contains(t, inputIssuePaths(issues), "inputs.replicas")
}

// Optional inputs without a default stay absent from the result so the
// renderer can tell "not set" apart from "empty".
func TestValidateInputs_OptionalAbsent(t *testing.T) {
	t.Parallel()
	tmpl := &schema.Template{
		Inputs: map[string]schema.Input{
			"comment": {Type: "string"},
		},
	}
	values, issues := schema.ValidateInputs(tmpl, nil)
	assert.Empty(t, issues)
	_, ok := values["comment"]
	assert.False(t, ok)
}

// mongodb declares upgrades 6.0 -> 7.0 -> 8.0: one release at a time, and
// no way back.
func TestValidateUpgrade(t *testing.T) {
	t.Parallel()
	tmpl := loadFixture(t, "mongodb.yaml")

	tag := func(v string) map[string]any { return map[string]any{"image_tag": v} }

	t.Run("listed change is allowed", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, schema.ValidateUpgrade(tmpl, tag("7.0"), tag("8.0")))
	})

	t.Run("unchanged value is allowed", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, schema.ValidateUpgrade(tmpl, tag("8.0"), tag("8.0")))
	})

	t.Run("first deploy is allowed", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, schema.ValidateUpgrade(tmpl, nil, tag("6.0")))
	})

	t.Run("skipping a release is refused", func(t *testing.T) {
		t.Parallel()
		issues := schema.ValidateUpgrade(tmpl, tag("6.0"), tag("8.0"))
		require.Len(t, issues, 1)
		assert.Equal(t, "inputs.image_tag", issues[0].Path)
		assert.Equal(t, schema.SeverityError, issues[0].Severity)
		assert.Equal(t, `cannot change from "6.0" to "8.0", allowed: [7.0]`, issues[0].Message)
	})

	t.Run("downgrade is refused", func(t *testing.T) {
		t.Parallel()
		issues := schema.ValidateUpgrade(tmpl, tag("8.0"), tag("7.0"))
		require.Len(t, issues, 1)
		assert.Equal(t, `cannot change from "8.0" to "7.0", "8.0" cannot be changed`, issues[0].Message)
	})

	t.Run("input without upgrades may change freely", func(t *testing.T) {
		t.Parallel()
		valkey := loadFixture(t, "valkey.yaml")
		previous := map[string]any{"maxmemory_policy": "noeviction"}
		next := map[string]any{"maxmemory_policy": "allkeys-lru"}
		assert.Empty(t, schema.ValidateUpgrade(valkey, previous, next))
	})

	t.Run("nil template", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, schema.ValidateUpgrade(nil, tag("6.0"), tag("8.0")))
	})
}
