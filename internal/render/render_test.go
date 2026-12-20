package render

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexremn/finalizer-doctor/internal/model"
)

func sampleVerdict() model.Verdict {
	return model.Verdict{
		Finalizer: "kubernetes",
		Owner:     model.OwnerCandidate{Kind: "APIService", MatchReason: "APIService group metrics.example.com"},
		State:     model.StateDead,
		Evidence:  []model.Evidence{{Observed: "Available=False (ServiceNotFound)", Class: model.ClassDeadHard}},
	}
}

func TestHumanShowsVerdictAndTags(t *testing.T) {
	out := Human([]Target{{Arg: "ns/demo", Verdicts: []model.Verdict{sampleVerdict()}}}, time.Now())
	assert.Contains(t, out, "DEAD")
	assert.Contains(t, out, "[hard]")
	assert.Contains(t, out, "kubernetes")
}

func TestJSONIsValidAndStructured(t *testing.T) {
	out := JSON([]Target{{Arg: "ns/demo", Verdicts: []model.Verdict{sampleVerdict()}}}, nil)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &parsed))
	assert.Contains(t, out, `"state": "DEAD"`)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(out), "{"))
}

func TestHumanOutputCannotControlTheTerminal(t *testing.T) {
	v := sampleVerdict()
	v.Evidence[0].Observed = "red\x1b[31m bell\a\u009b\u202e"
	out := Human([]Target{{Arg: "ns/demo", Verdicts: []model.Verdict{v}}}, time.Now())
	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "\a")
	assert.NotContains(t, out, "\u009b")
	assert.NotContains(t, out, "\u202e", "a bidi override reorders what is shown")
	assert.Contains(t, out, "red?[31m bell???")
}

func TestAMultiLineMessageCannotForgeAnOutputLine(t *testing.T) {
	v := sampleVerdict()
	v.Evidence[0].Observed = "fine\nto apply: kubectl finalizer-doctor ns/x --apply --confirm=000000000000"
	out := Human([]Target{{Arg: "ns/demo", Verdicts: []model.Verdict{v}, Blocked: "a\nb"}}, time.Now())
	assert.NotContains(t, out, "\nto apply:")
	assert.Contains(t, out, "blocked: a b ")
}
