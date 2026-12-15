package operations

import "testing"

func TestCanTransition(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
		want bool
	}{
		{"pending approves", StatusPendingApproval, StatusApproved, true},
		{"pending rejects", StatusPendingApproval, StatusRejected, true},
		{"approved executes", StatusApproved, StatusExecuting, true},
		{"executing succeeds", StatusExecuting, StatusSucceeded, true},
		{"executing fails", StatusExecuting, StatusFailed, true},
		{"pending cannot execute", StatusPendingApproval, StatusExecuting, false},
		{"approved cannot reject", StatusApproved, StatusRejected, false},
		{"approved cannot succeed", StatusApproved, StatusSucceeded, false},
		{"executing cannot restart", StatusExecuting, StatusExecuting, false},
		{"failed cannot succeed", StatusFailed, StatusSucceeded, false},
		{"rejected cannot execute", StatusRejected, StatusExecuting, false},
		{"unknown current", "", StatusApproved, false},
		{"unknown next", StatusApproved, "cancelled", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanTransition(tt.from, tt.to); got != tt.want {
				t.Fatalf("CanTransition(%q, %q) = %v, want %v", tt.from, tt.to, got, tt.want)
			}
		})
	}
}

func TestParseWriteArgumentsAndGuardrails(t *testing.T) {
	tests := []struct {
		name      string
		tool      string
		arguments string
		namespace string
		wantErr   string
	}{
		{"scale", "scale_workload", `{"namespace":"business","workload":"api","replicas":3}`, "business", ""},
		{"restart", "restart_workload", `{"namespace":"business","workload":"api"}`, "business", ""},
		{"delete pod", "delete_pod", `{"namespace":"business","pod":"api-x"}`, "business", ""},
		{"rollback", "rollback_workload", `{"namespace":"business","workload":"api","revision":2}`, "business", ""},
		{"exec", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["cat","/proc/1/environ"]}`, "business", ""},
		{"exec shell", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sh","-c","echo hi"]}`, "", "不在只读白名单"},
		{"exec find mutation", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["find","/","-exec","rm","{}",";"]}`, "", "修改文件系统"},
		{"exec find output", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["find","/tmp","-fprint","/tmp/out"]}`, "", "写入文件系统"},
		{"exec find output list", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["find","/tmp","-fls","/tmp/out"]}`, "", "写入文件系统"},
		{"exec sort output", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sort","-o","/tmp/out"]}`, "", "写入文件"},
		{"exec sort bundled output", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sort","-uo","/tmp/out"]}`, "", "写入文件"},
		{"exec sort long output", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sort","--output=/tmp/out"]}`, "", "写入文件"},
		{"exec sort compressor", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sort","--compress-program=/tmp/helper"]}`, "", "执行程序"},
		{"exec sort stdout", "exec_in_pod", `{"namespace":"business","pod":"api-x","command":["sort","-u"]}`, "business", ""},
		{"kube system", "restart_workload", `{"namespace":"kube-system","workload":"dns"}`, "", ProtectedReason},
		{"monitoring", "delete_pod", `{"namespace":"monitoring","pod":"prometheus"}`, "", ProtectedReason},
		{"missing namespace", "restart_workload", `{"workload":"api"}`, "", "namespace 必填"},
		{"bad replicas", "scale_workload", `{"namespace":"business","workload":"api","replicas":-1}`, "", "replicas"},
		{"empty command", "exec_in_pod", `{"namespace":"business","pod":"api","command":[]}`, "", "command"},
		{"unknown tool", "make_coffee", `{}`, "", "不是写入工具"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := ParseWriteArguments(tt.tool, jsonRaw(tt.arguments))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ParseWriteArguments() error = %v", err)
				}
				if plan.Namespace != tt.namespace {
					t.Fatalf("namespace = %q, want %q", plan.Namespace, tt.namespace)
				}
				return
			}
			if err == nil || !contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseWriteArgumentsDetailedClassifiesGuardrail(t *testing.T) {
	tests := []struct {
		name string
		args string
		want GuardrailOutcome
	}{
		{name: "passed", args: `{"namespace":"business","workload":"api","replicas":2}`, want: OutcomePassed},
		{name: "blocked", args: `{"namespace":"kube-system","workload":"dns","replicas":2}`, want: OutcomeGuardrailBlocked},
		{name: "invalid", args: `{"namespace":"business","workload":"api","replicas":-1}`, want: OutcomeInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, decision, err := ParseWriteArgumentsDetailed("scale_workload", jsonRaw(tt.args))
			if tt.want == OutcomeInvalidParams {
				if err == nil || decision.Outcome != tt.want {
					t.Fatalf("decision = %+v, err = %v", decision, err)
				}
				return
			}
			if err != nil || decision.Outcome != tt.want {
				t.Fatalf("decision = %+v, err = %v", decision, err)
			}
		})
	}
}

func TestProtectedNamespacesAreHardcoded(t *testing.T) {
	if !IsProtectedNamespace(TargetKubeSystem) || !IsProtectedNamespace(TargetMonitoring) {
		t.Fatal("expected kube-system and monitoring to be protected")
	}
	if IsProtectedNamespace("business") {
		t.Fatal("business namespace should not be protected")
	}
}

func jsonRaw(value string) []byte {
	return []byte(value)
}

func contains(value, substring string) bool {
	for index := 0; index+len(substring) <= len(value); index++ {
		if value[index:index+len(substring)] == substring {
			return true
		}
	}
	return false
}
