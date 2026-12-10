package server

import (
	"net/http"
)

// registerKnowledgeRoutes 注册知识星图与项目知识相关路由。
// 自 server.go buildHandler 原样拆出，注册内容与顺序不变。
func (a *App) registerKnowledgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/knowledge-map/index-policy", a.getKnowledgeIndexPolicy)
	mux.HandleFunc("PUT /api/knowledge-map/index-policy", a.putKnowledgeIndexPolicy)
	mux.HandleFunc("GET /api/knowledge-map/embedding-policy", a.getEmbeddingPolicy)
	mux.HandleFunc("PUT /api/knowledge-map/embedding-policy", a.putEmbeddingPolicy)
	mux.HandleFunc("GET /api/knowledge-map", a.knowledgeMap)
	mux.HandleFunc("GET /api/knowledge-map/identity", a.knowledgeMapIdentity)
	mux.HandleFunc("GET /api/knowledge-map/updates", a.knowledgeMapUpdates)
	mux.HandleFunc("POST /api/knowledge-map/paths", a.knowledgePaths)
	mux.HandleFunc("GET /api/knowledge-map/timeline", a.knowledgeTimeline)
	mux.HandleFunc("POST /api/knowledge-map/timeline/compare", a.knowledgeTimeline)
	mux.HandleFunc("GET /api/knowledge-map/timeline/topics", a.knowledgeTopicsAPI)
	mux.HandleFunc("PUT /api/knowledge-map/timeline/topics", a.knowledgeTopicsAPI)
	mux.HandleFunc("POST /api/knowledge-map/assist", a.knowledgeAssist)
	mux.HandleFunc("POST /api/knowledge-map/documents/search", a.knowledgeDocumentSearch)
	mux.HandleFunc("POST /api/knowledge-map/documents/reference", a.knowledgeDocumentReference)
	mux.HandleFunc("GET /api/project-knowledge", a.projectKnowledgeAPI)
	mux.HandleFunc("POST /api/project-knowledge", a.projectKnowledgeAPI)
}
