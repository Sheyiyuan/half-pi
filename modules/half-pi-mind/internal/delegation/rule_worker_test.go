package delegation

import (
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
)

func TestRuleWorkerRestrictsCatalogAndStopsAtApproval(t *testing.T) {
	for _, test := range []struct {
		name        string
		allowResult bool
		tool        string
		args        string
		tools       int
		reason      Reason
	}{
		{"logs stay out of the catalog", true, readLogTool, `{"task_id":"` + sourceTaskID + `","offset":0,"limit":20}`, 2, ReasonWorkerFailed},
		{"result needs an explicit grant", false, readResultTool, taskArgs(sourceTaskID), 1, ReasonWorkerFailed},
		{"grant does not replace D5 approval", true, readResultTool, taskArgs(sourceTaskID), 2, ReasonApprovalRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := workerRecord()
			record.RuleOrigin = &RuleOrigin{AllowResult: test.allowResult}
			record.CatalogVersion = RuleWorkerCatalogVersion(test.allowResult)
			step := callStep(evidenceCall("rule-attempt", test.tool, test.args))
			step.Check = func(request *llm.LLMRequest) error {
				if len(request.Tools) != test.tools {
					t.Errorf("rule model got %d tools, want %d", len(request.Tools), test.tools)
				}
				return nil
			}
			provider := llm.NewScriptedProvider(step)
			evidence := &evidenceFixture{}
			worker := NewApprovalGatedWorker(provider, evidence, nil, nil, fixedWorkerEstimate(300), EvidenceApproval{})
			outcome, err := worker(t.Context(), record)
			if err != nil || outcome.Reason != test.reason || len(evidence.queries) != 0 || provider.Calls() != 1 {
				t.Fatalf("rule attempted approval or evidence dispatch: outcome=%+v err=%v calls=%d evidence=%v",
					outcome, err, provider.Calls(), evidence.queries)
			}
		})
	}
}
