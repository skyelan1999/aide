package server

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func (a *App) requirementsDir() string {
	return a.cacheContainer + "/system-docs/requirements"
}

// nextRequirementNumber 扫描需求目录已有 REQ-*.md，返回下一个可用编号（从 1 开始）。
func (a *App) nextRequirementNumber(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1
	}
	re := regexp.MustCompile(`^REQ-(\d+)-`)
	max := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := re.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(m[1], "%d", &n); err == nil && n > max {
			max = n
		}
	}
	return max + 1
}

// sanitizeReqTitle 把标题清洗成安全文件名片段（保留中文/字母/数字/连字符）。
func sanitizeReqTitle(title string) string {
	re := regexp.MustCompile(`[^\p{Han}\w-]+`)
	s := re.ReplaceAllString(title, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if rs := []rune(s); len(rs) > 40 {
		s = string(rs[:40])
	}
	if s == "" {
		s = "untitled"
	}
	return s
}

// requirementSection 从 content 中提取指定 ## 标题下的正文；缺失返回空串。
func requirementSection(content, name string) string {
	lines := strings.Split(content, "\n")
	var buf []string
	capturing := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "## ") {
			heading := strings.TrimSpace(strings.TrimPrefix(t, "## "))
			if capturing {
				break
			}
			if heading == name {
				capturing = true
				continue
			}
		}
		if capturing {
			buf = append(buf, ln)
		}
	}
	return strings.TrimSpace(strings.Join(buf, "\n"))
}

// createRequirement 创建需求文档并更新索引（需求阶段强流程工具）。
func (a *App) createRequirement(title, content, related string) string {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	title = strings.TrimSpace(title)
	if title == "" {
		return "缺少 title 参数"
	}
	dir, destination, publish, cleanup, err := a.prepareGeneratedDocDir("requirements")
	if err != nil {
		return "读取自动系统文档目录失败: " + err.Error()
	}
	defer cleanup()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "创建需求目录失败: " + err.Error()
	}
	num := a.nextRequirementNumber(dir)
	id := fmt.Sprintf("REQ-%03d", num)
	fileName := fmt.Sprintf("REQ-%03d-%s.md", num, sanitizeReqTitle(title))
	indexFile := "requirements-index.md"
	// PjPlan 启用时按十进制分类命名需求与索引；未启用或配置不完整时沿用原命名。
	if pjName, pjErr := a.pjplanNextAvailableFilename(dir, "19812", "md"); pjErr == nil {
		fileName = pjName
		if pjIndex, idxErr := a.pjplanFilename("1202", "md"); idxErr == nil {
			indexFile = pjIndex
		}
	}
	filePath := filepath.Join(dir, fileName)
	now := time.Now().Format("2006-01-02 15:04:05")
	relatedDisp := strings.TrimSpace(related)
	if relatedDisp == "" {
		relatedDisp = "无"
	}
	desc := requirementSection(content, "需求描述")
	if desc == "" && !strings.Contains(content, "## 需求描述") {
		desc = strings.TrimSpace(content)
	}
	if desc == "" {
		desc = "（待补充）"
	}
	section := func(name string) string {
		v := requirementSection(content, name)
		if v == "" {
			return "（待补充）"
		}
		return v
	}
	doc := fmt.Sprintf(`# %s · %s

- 编号：%s
- 创建时间：%s
- 状态：待评审
- 关联需求：%s

## 需求描述
%s

## 目标
%s

## 范围
%s

## 验收标准
%s

## 技术考量
%s
`, id, title, id, now, relatedDisp, desc, section("目标"), section("范围"), section("验收标准"), section("技术考量"))
	if err := os.WriteFile(filePath, []byte(doc), 0644); err != nil {
		return "写入需求文档失败: " + err.Error()
	}
	if err := a.rewriteRequirementsIndex(dir, indexFile); err != nil {
		return "需求已建档，但索引更新失败: " + err.Error()
	}
	if err := publish(filepath.Base(filePath), indexFile); err != nil {
		return "同步文档失败: " + err.Error()
	}
	return fmt.Sprintf("需求已建档：%s · %s\n文件：%s\n索引已更新", id, title, path.Join(destination, filepath.Base(filePath)))
}

// rewriteRequirementsIndex 按文档内容中的需求编号扫描目录下的 Markdown，
// 同时兼容 REQ-*.md 与 PjPlan 分类命名，索引写入 indexFile。
func (a *App) rewriteRequirementsIndex(dir, indexFile string) error {
	type info struct {
		num                                int
		id, name, status, created, related string
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	reName := regexp.MustCompile(`^REQ-(\d+)-`)
	reBody := regexp.MustCompile(`- 编号：REQ-(\d+)`)
	var list []info
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		// 既认 REQ-*.md 文件名，也认正文编号，兼容 PjPlan 分类命名的需求文档。
		m := reName.FindStringSubmatch(e.Name())
		if m == nil {
			if readErr != nil {
				continue
			}
			m = reBody.FindStringSubmatch(string(body))
			if m == nil {
				continue
			}
		}
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		row := info{num: n, id: fmt.Sprintf("REQ-%03d", n), name: strings.TrimSuffix(e.Name(), ".md"), status: "待评审", created: "", related: "无"}
		{
			for _, ln := range strings.Split(string(body), "\n") {
				t := strings.TrimSpace(ln)
				switch {
				case strings.HasPrefix(t, "# REQ-"):
					if i := strings.Index(t, "·"); i >= 0 {
						row.name = strings.TrimSpace(t[i+len("·"):])
					}
				case strings.HasPrefix(t, "- 状态："):
					row.status = strings.TrimSpace(strings.TrimPrefix(t, "- 状态："))
				case strings.HasPrefix(t, "- 创建时间："):
					row.created = strings.TrimSpace(strings.TrimPrefix(t, "- 创建时间："))
				case strings.HasPrefix(t, "- 关联需求："):
					row.related = strings.TrimSpace(strings.TrimPrefix(t, "- 关联需求："))
				}
			}
		}
		if len(row.created) >= 10 {
			row.created = row.created[:10]
		}
		list = append(list, row)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].num < list[j].num })
	var b strings.Builder
	b.WriteString("# 需求索引\n\n| 编号 | 名称 | 状态 | 创建时间 | 关联 |\n|------|------|------|----------|------|\n")
	for _, r := range list {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", r.id, r.name, r.status, r.created, r.related)
	}
	fmt.Fprintf(&b, "\n共 %d 个需求\n", len(list))
	return os.WriteFile(filepath.Join(dir, indexFile), []byte(b.String()), 0644)
}

// designPhasePrompt 设计阶段强流程提示。
const designPhasePrompt = `
【设计阶段强流程】你当前处于方案设计阶段。必须严格执行：
1. 先阅读相关 REQ-xxx 需求文档（尤其关联需求）；绑定自动系统文档时使用 read_file(source="system-docs", path="requirements/文件名.md")，未绑定时读取项目缓存 system-docs/requirements/。
2. 调用 create_design 工具创建/更新设计文档（必须调用，不可跳过）
3. 主动列举关键决策点、可选方案及其取舍；涉及复杂结构用 create_diagram 生成 .drawio 图
4. 文档须覆盖：开发流程、依赖条件、架构需求、待确认项（主动澄清）、变更记录
5. 完成后回复用户设计编号（DESIGN-xxx）、名称与文档位置`

// implementationPhasePrompt 实施阶段强流程提示。
const implementationPhasePrompt = `
【实施阶段强流程】你当前处于编码实施阶段。必须严格执行：
1. 在工作目录 /workspace 内实际编写/修改代码，自动安装依赖，不能只描述不写代码
2. 实现后必须用 run_shell 实际运行编译与测试（如 go build ./...、go test ./...），依据真实输出迭代
3. 完成后调用 record_implementation 记录：实现内容、修改的文件、验证结果（必须基于真实运行）
4. 完成后回复用户实施编号（IMPL-xxx）与结果摘要`

// verifyPhasePrompt 验证阶段强流程提示。
const verifyPhasePrompt = `
【验证阶段强流程】你当前处于质量验证阶段。必须严格执行：
1. 先用 read_file 阅读相关 REQ-xxx / DESIGN-xxx / IMPL-xxx 文档
2. 在工作目录编写真实的自动化测试代码，并用 run_shell 真实运行（go test、curl、编译等）
3. 测试报告必须基于真实运行结果，禁止把"计划执行/未运行"写成"通过"
4. 调用 record_verification 记录测试报告，回复用户验证编号（TEST-xxx）与真实结论`

const problemSolvingPhasePrompt = `
【问题分析阶段强流程】你的任务是帮助用户分析其描述的问题，并以证据形成可复核结论。默认分析对象是用户报告的业务、设备、网络、项目或流程问题；不要把任务转成分析 aide、AI 模型或你自己的回答，除非用户明确指出它们就是待诊断对象。
1. 先整理【用户问题】、【背景】、【影响/范围】和【期望结果】。区分用户提供的事实、当前缺失信息和你的推断；如缺少会改变排查方向的关键信息，用 ask_user 一次只问一个问题。
2. 围绕该问题提出多个可能原因，列出每项的支持证据、反证或待验证证据和优先级。只检查与用户问题直接相关的文件、日志、引用资料或测试；需要命令时只运行安全且相关的检查，不得把未运行写成已验证。
3. 必须调用 create_diagram 生成工作区内的 .drawio 问题分析图，体现问题、背景信号、可能原因、验证/排除情况和建议动作。
4. 必须调用 record_problem_report 持久化报告，并传入生成的 diagramPath。content 按 Markdown 二级标题覆盖：## 问题、## 背景、## 排查方向、## RCA 图、## 测试、## 结论、## 建议。明确标注已验证、待验证、被排除。
5. 最终面向用户输出同样结构的简明分析，给出报告与图路径；即使现有证据不足，也要明确说明不确定性和下一步需要的资料。`

// phaseDocSpec 描述一个"文档驱动"工作流阶段的编号/目录/索引/章节约定。
type phaseDocSpec struct {
	prefix     string   // REQ / DESIGN / IMPL / TEST
	subdir     string   // system-docs 下子目录名
	indexFile  string   // 索引文件名
	indexTitle string   // 索引标题
	sections   []string // 文档模板章节
}

// nextDocNumber 扫描 dir 下 {PREFIX}-(\d+)- 文件，返回下一个可用编号（从 1 开始）。
func nextDocNumber(dir, prefix string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 1
	}
	re := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `-(\d+)-`)
	max := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := re.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(m[1], "%d", &n); err == nil && n > max {
			max = n
		}
	}
	return max + 1
}

// rewriteDocIndex 扫描 dir 下所有 {PREFIX}-*.md，按编号升序重写索引文件。
func rewriteDocIndex(dir, prefix, indexFile, indexTitle string) error {
	type row struct {
		num                                int
		id, name, status, created, related string
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	re := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `-(\d+)-`)
	var list []row
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := re.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		var n int
		fmt.Sscanf(m[1], "%d", &n)
		r := row{num: n, id: fmt.Sprintf("%s-%03d", prefix, n), name: strings.TrimSuffix(e.Name(), ".md"), status: "待评审", created: "", related: "无"}
		if body, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			for _, ln := range strings.Split(string(body), "\n") {
				t := strings.TrimSpace(ln)
				switch {
				case strings.HasPrefix(t, "# "+prefix+"-"):
					if i := strings.Index(t, "·"); i >= 0 {
						r.name = strings.TrimSpace(t[i+len("·"):])
					}
				case strings.HasPrefix(t, "- 状态："):
					r.status = strings.TrimSpace(strings.TrimPrefix(t, "- 状态："))
				case strings.HasPrefix(t, "- 创建时间："):
					r.created = strings.TrimSpace(strings.TrimPrefix(t, "- 创建时间："))
				case strings.HasPrefix(t, "- 关联："):
					r.related = strings.TrimSpace(strings.TrimPrefix(t, "- 关联："))
				}
			}
		}
		if len(r.created) >= 10 {
			r.created = r.created[:10]
		}
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].num < list[j].num })
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n| 编号 | 名称 | 状态 | 创建时间 | 关联 |\n|------|------|------|----------|------|\n", indexTitle)
	for _, r := range list {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", r.id, r.name, r.status, r.created, r.related)
	}
	fmt.Fprintf(&b, "\n共 %d 个文档\n", len(list))
	return os.WriteFile(filepath.Join(dir, indexFile), []byte(b.String()), 0644)
}

// createDoc 文档驱动阶段的通用建档：分配编号、写模板、重写索引。
func (a *App) createDoc(spec phaseDocSpec, title, content, related string) string {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	title = strings.TrimSpace(title)
	if title == "" {
		return "缺少 title 参数"
	}
	dir, destination, publish, cleanup, err := a.prepareGeneratedDocDir(spec.subdir)
	if err != nil {
		return "读取自动系统文档目录失败: " + err.Error()
	}
	defer cleanup()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "创建文档目录失败: " + err.Error()
	}
	num := nextDocNumber(dir, spec.prefix)
	id := fmt.Sprintf("%s-%03d", spec.prefix, num)
	fileName := fmt.Sprintf("%s-%03d-%s.md", spec.prefix, num, sanitizeReqTitle(title))
	filePath := filepath.Join(dir, fileName)
	now := time.Now().Format("2006-01-02 15:04:05")
	relatedDisp := strings.TrimSpace(related)
	if relatedDisp == "" {
		relatedDisp = "无"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s · %s\n\n- 编号：%s\n- 创建时间：%s\n- 状态：待评审\n- 关联：%s\n", id, title, id, now, relatedDisp)
	for _, sec := range spec.sections {
		v := requirementSection(content, sec)
		if v == "" {
			v = "（待补充）"
		}
		fmt.Fprintf(&b, "\n## %s\n%s\n", sec, v)
	}
	if err := os.WriteFile(filePath, []byte(b.String()), 0644); err != nil {
		return "写入文档失败: " + err.Error()
	}
	if err := rewriteDocIndex(dir, spec.prefix, spec.indexFile, spec.indexTitle); err != nil {
		return "已建档，但索引更新失败: " + err.Error()
	}
	if err := publish(fileName, spec.indexFile); err != nil {
		return "同步文档失败: " + err.Error()
	}
	return fmt.Sprintf("已建档：%s · %s\n文件：%s\n索引已更新", id, title, path.Join(destination, fileName))
}

// joinRelated 合并非空关联编号为逗号分隔串。
func joinRelated(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

// createDesign 设计阶段建档工具。
func (a *App) createDesign(title, content, reqId, related string) string {
	return a.createDoc(phaseDocSpec{
		prefix: "DESIGN", subdir: "designs", indexFile: "designs-index.md", indexTitle: "设计索引",
		sections: []string{"开发流程", "依赖条件", "架构需求", "待确认项", "变更记录"},
	}, title, content, joinRelated(reqId, related))
}

// recordImplementation 实施阶段记录工具。
func (a *App) recordImplementation(title, content, reqId, designId string) string {
	return a.createDoc(phaseDocSpec{
		prefix: "IMPL", subdir: "implementations", indexFile: "implementations-index.md", indexTitle: "实施索引",
		sections: []string{"实现内容", "修改文件", "验证结果", "遗留事项"},
	}, title, content, joinRelated(reqId, designId))
}

// recordVerification 验证阶段记录工具。
func (a *App) recordVerification(title, content, reqId, designId, implId string) string {
	return a.createDoc(phaseDocSpec{
		prefix: "TEST", subdir: "verifications", indexFile: "verifications-index.md", indexTitle: "验证索引",
		sections: []string{"测试环境", "测试用例", "运行结果", "结论与缺陷"},
	}, title, content, joinRelated(reqId, designId, implId))
}

func (a *App) recordProblemReport(title, content, diagramPath string) string {
	diagramPath = strings.TrimSpace(diagramPath)
	if diagramPath == "" {
		return "缺少 diagramPath 参数：请先创建 draw.io RCA 图"
	}
	if requirementSection(content, "RCA 图") == "" {
		content = strings.TrimSpace(content) + "\n\n## RCA 图\n" + diagramPath + "\n"
	}
	return a.createDoc(phaseDocSpec{
		prefix: "RCA", subdir: "problem-reports", indexFile: "problem-reports-index.md", indexTitle: "问题解决报告索引",
		sections: []string{"问题", "背景", "排查方向", "RCA 图", "测试", "结论", "建议"},
	}, title, content, "draw.io: "+diagramPath)
}
