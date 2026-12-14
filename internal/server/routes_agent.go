package server

import (
	"net/http"
)

// registerAgentRoutes 注册审批、执行策略与任务编排相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/harness-config", a.harnessConfigHandler)
	mux.HandleFunc("PUT /api/harness-config", a.harnessConfigHandler)
	mux.HandleFunc("DELETE /api/harness-config", a.harnessConfigHandler)
	mux.HandleFunc("GET /api/harness-config/workspace", a.harnessConfigHandler)
	mux.HandleFunc("PUT /api/harness-config/workspace", a.harnessConfigHandler)
	mux.HandleFunc("DELETE /api/harness-config/workspace", a.harnessConfigHandler)
	mux.HandleFunc("GET /api/execution-policy", a.getExecutionPolicy)
	mux.HandleFunc("PUT /api/execution-policy", a.putExecutionPolicy)
	mux.HandleFunc("GET /api/execution-policy/workspace", a.getWorkspaceExecutionPolicy)
	mux.HandleFunc("PUT /api/execution-policy/workspace", a.putWorkspaceExecutionPolicy)
	mux.HandleFunc("DELETE /api/execution-policy/workspace", a.clearWorkspaceExecutionPolicy)
	mux.HandleFunc("GET /api/management-proposals", a.listManagementProposals)
	mux.HandleFunc("GET /api/management-proposals/{id}", a.getManagementProposal)
	mux.HandleFunc("POST /api/management-proposals/{id}/{action}", a.resolveManagementProposal)
	mux.HandleFunc("GET /api/management-proposals/{id}/package", a.downloadManagementPackage)
	mux.HandleFunc("GET /api/skills", a.listSkillReferences)
	mux.HandleFunc("PATCH /api/skills/{id}", a.manageSkillReference)
	mux.HandleFunc("DELETE /api/skills/{id}", a.manageSkillReference)
	mux.HandleFunc("GET /api/system-skills", a.listSystemSkills)
	mux.HandleFunc("POST /api/skill-library/{action}", a.skillLibraryAPI)
	mux.HandleFunc("POST /api/professional-workflow/control", a.pwControlHTTP)
	mux.HandleFunc("GET /api/core/schema", a.coreSchemaAPI)
	mux.HandleFunc("GET /api/core/events", a.coreEventsAPI)
	mux.HandleFunc("GET /api/approval-policy", a.getApprovalPolicy)
	mux.HandleFunc("PUT /api/approval-policy", a.updateApprovalPolicy)
	mux.HandleFunc("DELETE /api/approval-policy/rules", a.clearApprovalRules)
	mux.HandleFunc("GET /api/approval-policy/rules", a.listApprovalRules)
	mux.HandleFunc("PUT /api/approval-policy/rules/{rule}", a.updateApprovalRule)
	mux.HandleFunc("DELETE /api/approval-policy/rules/{rule}", a.updateApprovalRule)
	mux.HandleFunc("GET /api/approval-audit/verify", a.verifySessionApprovalAudit)
}
