package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestAgentSLOMetricsRendered(t *testing.T) {
	ObserveAgentRunStart()
	ObserveAgentRunEnd("done", 2*time.Second)
	ObserveAgentRunEnd("canceled", time.Second)
	ObserveAgentFirstToken(150 * time.Millisecond)
	ObserveAgentToolCall()
	ObserveAgentApproval()

	out := render()
	for _, want := range []string{
		"modernchat_agent_slo_runs_total{status=\"started\"}",
		"modernchat_agent_slo_runs_total{status=\"done\"}",
		"modernchat_agent_slo_runs_total{status=\"canceled\"}",
		"modernchat_agent_slo_run_duration_seconds_sum",
		"modernchat_agent_slo_first_token_seconds_sum",
		"modernchat_agent_slo_tool_calls_total",
		"modernchat_agent_slo_approvals_total",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("metrics 缺少 %s", want)
		}
	}
}
