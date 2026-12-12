package mcp

func writeToolAnnotations() map[string]any {
	return map[string]any{
		"readOnlyHint":    false,
		"destructiveHint": true,
		"idempotentHint":  false,
		"openWorldHint":   true,
	}
}

func scaleWorkloadTool() map[string]any {
	return map[string]any{
		"name":        "scale_workload",
		"description": "调整 Deployment 或 StatefulSet 副本数；调用创建待审批操作。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"namespace", "workload", "replicas"},
			"properties": map[string]any{
				"target_id":         map[string]any{"type": "string"},
				"incident_id":       map[string]any{"type": "string"},
				"diagnosis_id":      map[string]any{"type": "string"},
				"remediation_index": map[string]any{"type": "integer", "minimum": 0},
				"namespace":         map[string]any{"type": "string"},
				"kind":              map[string]any{"type": "string", "enum": []string{"Deployment", "StatefulSet"}},
				"workload":          map[string]any{"type": "string"},
				"replicas":          map[string]any{"type": "integer", "minimum": 0, "maximum": 1000},
			},
			"additionalProperties": false,
		},
		"annotations": writeToolAnnotations(),
	}
}

func restartWorkloadTool() map[string]any {
	return map[string]any{
		"name":        "restart_workload",
		"description": "触发 Deployment、StatefulSet 或 DaemonSet 滚动重启；调用创建待审批操作。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"namespace", "workload"},
			"properties": map[string]any{
				"target_id":         map[string]any{"type": "string"},
				"incident_id":       map[string]any{"type": "string"},
				"diagnosis_id":      map[string]any{"type": "string"},
				"remediation_index": map[string]any{"type": "integer", "minimum": 0},
				"namespace":         map[string]any{"type": "string"},
				"kind":              map[string]any{"type": "string", "enum": []string{"Deployment", "StatefulSet", "DaemonSet"}},
				"workload":          map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		"annotations": writeToolAnnotations(),
	}
}

func deletePodTool() map[string]any {
	return map[string]any{
		"name":        "delete_pod",
		"description": "删除指定 Pod；调用创建待审批操作。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"namespace", "pod"},
			"properties": map[string]any{
				"target_id":         map[string]any{"type": "string"},
				"incident_id":       map[string]any{"type": "string"},
				"diagnosis_id":      map[string]any{"type": "string"},
				"remediation_index": map[string]any{"type": "integer", "minimum": 0},
				"namespace":         map[string]any{"type": "string"},
				"pod":               map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		"annotations": writeToolAnnotations(),
	}
}

func rollbackWorkloadTool() map[string]any {
	return map[string]any{
		"name":        "rollback_workload",
		"description": "回滚 Deployment 到历史 revision；revision 缺省时回滚到上一个版本。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"namespace", "workload"},
			"properties": map[string]any{
				"target_id":         map[string]any{"type": "string"},
				"incident_id":       map[string]any{"type": "string"},
				"diagnosis_id":      map[string]any{"type": "string"},
				"remediation_index": map[string]any{"type": "integer", "minimum": 0},
				"namespace":         map[string]any{"type": "string"},
				"workload":          map[string]any{"type": "string"},
				"revision":          map[string]any{"type": "integer", "minimum": 0},
			},
			"additionalProperties": false,
		},
		"annotations": writeToolAnnotations(),
	}
}

func execInPodTool() map[string]any {
	return map[string]any{
		"name":        "exec_in_pod",
		"description": "在指定 Pod 容器内执行命令；调用创建待审批操作。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"namespace", "pod", "command"},
			"properties": map[string]any{
				"target_id":         map[string]any{"type": "string"},
				"incident_id":       map[string]any{"type": "string"},
				"diagnosis_id":      map[string]any{"type": "string"},
				"remediation_index": map[string]any{"type": "integer", "minimum": 0},
				"namespace":         map[string]any{"type": "string"},
				"pod":               map[string]any{"type": "string"},
				"container":         map[string]any{"type": "string"},
				"command":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
			},
			"additionalProperties": false,
		},
		"annotations": writeToolAnnotations(),
	}
}

func getOperationTool() map[string]any {
	return map[string]any{
		"name":        "get_operation",
		"description": "读取操作状态、结果摘要、发起者与审批信息。",
		"inputSchema": map[string]any{
			"type":                 "object",
			"required":             []string{"operation_id"},
			"properties":           map[string]any{"operation_id": map[string]any{"type": "string"}},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func searchKnowledgeTool() map[string]any {
	return map[string]any{
		"name":        "search_knowledge",
		"description": "按关键词与语义混合检索已发布的 SOP 和案例。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"q"},
			"properties": map[string]any{
				"q":               map[string]any{"type": "string", "minLength": 1},
				"type":            map[string]any{"type": "string", "enum": []string{"sop", "case"}},
				"tag":             map[string]any{"type": "string"},
				"middleware_type": map[string]any{"type": "string", "enum": []string{"redis", "kafka", "mysql", "nginx"}},
				"incident_ref":    map[string]any{"type": "string"},
				"page":            map[string]any{"type": "integer", "minimum": 1, "default": 1},
				"page_size":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}
