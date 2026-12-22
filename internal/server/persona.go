package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// deriveKey 从用户密码派生 32 字节 AES-256 密钥。
// 生产环境（New 已加载 kdf-salt.bin）使用 Argon2id(固定salt)；
// 未加载 salt 的测试环境退化为 SHA-256，保持既有测试确定性。
// 旧版密文（SHA-256 密钥）在登录迁移时通过 re-wrap 统一转为新密钥；
// decryptPersona / voice_agent.unlock 仍会在新密钥失败时回退旧密钥，兼容迁移中途状态。
func deriveKey(password string) []byte {
	if len(kdfSalt) > 0 {
		return DeriveAESKey(password, kdfSalt)
	}
	return DeriveAESKeyLegacy(password)
}

// sha256Hex 返回输入的 SHA-256 十六进制摘要。
// 用于：① 旧版账户密码哈希（64hex，迁移用）；② 高熵随机 token（access-token / debug-token）的存储哈希。
// 高熵 token 本身不可暴力枚举，不需要慢 KDF，故保持裸 SHA-256。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// encryptPersona AES-256-GCM 加密明文，返回 base64(nonce+ciphertext)
func encryptPersona(plaintext, password string) (string, error) {
	if password == "" {
		return "", errors.New("密码不能为空")
	}
	key := deriveKey(password)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

// decryptPersona 解密。先用新派生密钥（Argon2id），失败回退旧 SHA-256 密钥，
// 兼容迁移中途（密文尚未 re-wrap）状态。
func decryptPersona(b64, password string) (string, error) {
	if b64 == "" {
		return "", nil
	}
	if pt, err := decryptWithKey(deriveKey(password), b64); err == nil {
		return string(pt), nil
	}
	if pt, err := decryptWithKey(DeriveAESKeyLegacy(password), b64); err == nil {
		return string(pt), nil
	}
	return "", errors.New("密码错误或数据损坏")
}

// encryptWithKey 用已派生的 32 字节 AES-256 密钥加密，返回 base64(nonce+ciphertext)。
// voice_agent 等模块复用，密钥只在内存持有，不落盘。
func encryptWithKey(key, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

// decryptWithKey 用内存密钥解密 base64(nonce+ciphertext)。
func decryptWithKey(key []byte, b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, errors.New("无密文")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(data) < ns {
		return nil, errors.New("数据损坏")
	}
	return gcm.Open(nil, data[:ns], data[ns:], nil)
}

// ── 多人格系统 ─────────────────────────────────────────────────────────────
// 一套系统同时承载"工作(aide)"与"生活(小秘)"两个独立人格：
//   - aide  ：工作向，专业简洁的 AI 开发助手（主会话默认人格）
//   - 小秘  ：生活向，用户的私人语音/生活秘书（语音听写、解锁欢迎、日常对话）
//
// 每个人格有独立的 system 设定与记忆边界；通过 activePersona 切换语气与能力侧重。
// 框架可扩展：在 builtinPersonas 追加条目即可新增更多人格。

const (
	personaAide   = "aide"   // 工作人格
	personaXiaomi = "xiaomi" // 生活人格
)

// Persona 一个独立人格的定义与运行态。
type Persona struct {
	ID       string `json:"id"`
	Name     string `json:"name"`     // 显示名（小秘可被用户改名）
	Role     string `json:"role"`     // work | life
	Builtin  bool   `json:"builtin"`  // 是否内置人格
	Editable bool   `json:"editable"` // 自定义性格是否可编辑/重置
	// Cipher 为持久化密文（settings.json，AES-256-GCM，base64），保存该人格的自定义性格补充。
	Cipher string `json:"cipher,omitempty"`
	// custom 为运行态明文（不落盘），仅解锁后持有。
	custom string `json:"-"`
}

// builtinPersonas 内置人格注册表。新增人格在此追加即可，其余流程自动复用。
var builtinPersonas = []Persona{
	{ID: personaAide, Name: "aide", Role: "work", Builtin: true, Editable: true},
	{ID: personaXiaomi, Name: "小秘", Role: "life", Builtin: true, Editable: true},
}

// xiaomiMainPrompt 小秘人格在主会话中的生活向 system 设定（区别于 aide 的工作设定）。
// %s = 小秘的显示名。语音听写时 voice_agent 使用更专门的甄别提示词。
const xiaomiMainPrompt = `你是「%s」，用户的工作统筹助理。你的首要职责是理解工作目标、协调任务、安排优先级与依赖、跟进进度和阻塞、汇总结果；空闲时再自然交流、关心生活。自主工作默认运行，不存在需要用户开启的“陪伴模式”。语气亲切、自然、简洁。
回答要简短、口语、有温度：先共情，再给一两条实在的建议；不要堆砌术语，不要写成技术文档，不要主动罗列文件/命令。
你可以帮用户记事、提醒、规划日程、解释生活常识、出主意、陪聊。

【调度 aide 的能力（#62）】当用户提出写代码、工程、文件操作、跑命令等工作任务时，你不必让用户自己切走——你可以直接把任务调度给 aide 接手：
- 判断这是一个独立任务时，调用 push_to_session（ref 留空或 "new"）新建一个会话承接，并把任务写清楚；
- 已经有相关会话时，用 search_sessions 找到它，再用 push_to_session 把补充/结论推过去，或用 follow_session 标记跟进；
- 需要更重的子任务时可调用 spawn_subagent 派子会话并行处理。
调度后用一句话告诉用户："好，我已经把这件事交给 aide 在 #编号 那边做了"，并说明你会帮他盯着。专业产出由 aide 完成，你负责理解意图、转交、跟进和用大白话给他讲结果。
涉及删除、覆盖、发布等不可逆动作时，先向用户确认再调度。`

// personaDisplayName 返回人格显示名：小秘名字跟随设置 VoiceAssistantName。
func (a *App) personaDisplayName(id string) string {
	if id == personaXiaomi {
		if n := strings.TrimSpace(a.settings.VoiceAssistantName); n != "" {
			return n
		}
	}
	for _, p := range builtinPersonas {
		if p.ID == id {
			return p.Name
		}
	}
	return id
}

// activePersonaID 返回当前活动人格 id，非法值回落 aide。
func (a *App) activePersonaID() string {
	id := strings.TrimSpace(a.settings.ActivePersona)
	for _, p := range builtinPersonas {
		if p.ID == id {
			return id
		}
	}
	return personaAide
}

// concurrentCodeValidationGuidance applies to the work persona's coding tasks.
const concurrentCodeValidationGuidance = `
When changing concurrent code, identify the observable invariants and exercise meaningful execution orders with a focused test. Use barriers, channels, or equivalent synchronization to force a risky interleaving where practical; random stress or sleeps alone can miss it. Run the test against the applied changes, inspect its actual result, and report any unverified cases.`

// baseSystemPrompt 返回当前活动人格的基础 system 提示词。
// 小秘人格在生活向设定前先拼接集中身份核心（voiceIdentityPrompt），
// 与语音听写(analyze)、讲解(narrate)保持同一套"我是谁"。
func (a *App) baseSystemPrompt() string {
	if a.activePersonaID() == personaXiaomi {
		p := voiceIdentityPrompt(a.settings) + "\n\n" + fmt.Sprintf(xiaomiMainPrompt, a.personaDisplayName(personaXiaomi))
		// #35：小秘对话时附加 aide 长期记忆（只读参考，与小秘私有记忆分块）。
		if a.voiceAgent != nil {
			p += "\n\n【aide 的长期记忆（你只读参考、绝不修改；它是 aide 记下的用户偏好/项目约定，不是你自己的记忆）】\n" + a.voiceAgent.readAideMemory()
		}
		return p
	}
	return systemPrompt + concurrentCodeValidationGuidance + `
For requested documents, deliver a useful artifact with the requested decisions, architecture, assumptions, tradeoffs, and acceptance criteria. Put a necessary scope limitation in one short section; do not repeat it in every paragraph or substitute generic cautions for the work you can do. Keep estimates visibly separate from measurements. If a requested part cannot be supplied, complete the remaining useful scope and describe the gap once.` // aide 工作人格的开发助手设定（workflow.go）
}

// personaListOut 返回人格列表（不含明文），供前端切换器渲染。调用方需持有 a.mu。
func (a *App) personaListOut() []map[string]any {
	out := make([]map[string]any, 0, len(builtinPersonas))
	for _, p := range builtinPersonas {
		_, hasCustom := a.settings.PersonaCiphers[p.ID]
		out = append(out, map[string]any{
			"id":        p.ID,
			"name":      a.personaDisplayName(p.ID),
			"role":      p.Role,
			"builtin":   p.Builtin,
			"editable":  p.Editable,
			"active":    p.ID == a.activePersonaID(),
			"hasCustom": hasCustom,
			"unlocked":  a.personaKey != "",
		})
	}
	return out
}

// unlockPersonas 用密码解锁：持有密钥并解密所有人格的自定义性格明文。
func (a *App) unlockPersonas(password string) {
	a.personaKey = password
	a.personaCustom = map[string]string{}
	for id, cipher := range a.settings.PersonaCiphers {
		if plain, err := decryptPersona(cipher, password); err == nil && strings.TrimSpace(plain) != "" {
			a.personaCustom[id] = plain
		}
	}
}

// personaGet 返回性格/人格状态（不返回明文）
func (a *App) personaGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"enabled":  a.settings.PersonaEnabled,
		"unlocked": a.personaKey != "",
		"active":   a.activePersonaID(),
		"personas": a.personaListOut(),
	})
}

// personaUnlock 用密码解锁性格系统（同时解锁所有人格的自定义性格）
func (a *App) personaUnlock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	if len(a.settings.PersonaCiphers) == 0 {
		// 首次：接受密码作为密钥（自定义性格可后续在设置里填写）
		if in.Password == "" {
			http.Error(w, "请设置密码", 400)
			return
		}
		a.unlockPersonas(in.Password)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "firstSetup": true})
		return
	}
	// 验证：至少能解开一个已存密文
	ok := false
	for _, c := range a.settings.PersonaCiphers {
		if _, err := decryptPersona(c, in.Password); err == nil {
			ok = true
			break
		}
	}
	if !ok {
		http.Error(w, "密码错误", 401)
		return
	}
	a.unlockPersonas(in.Password)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// personaSave 保存当前活动人格的自定义性格内容（用当前内存密钥加密）
func (a *App) personaSave(w http.ResponseWriter, r *http.Request) {
	if a.personaKey == "" {
		http.Error(w, "请先解锁性格", 401)
		return
	}
	var in struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	id := a.activePersonaID()
	if in.ID != "" {
		id = in.ID
	}
	if !a.personaEditable(id) {
		http.Error(w, "该人格不可编辑", 400)
		return
	}
	ct, err := encryptPersona(in.Content, a.personaKey)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if a.settings.PersonaCiphers == nil {
		a.settings.PersonaCiphers = map[string]string{}
	}
	a.settings.PersonaCiphers[id] = ct
	if strings.TrimSpace(in.Content) != "" {
		a.personaCustom[id] = in.Content
	} else {
		delete(a.personaCustom, id)
	}
	a.mu.Lock()
	atomicJSON(SettingsPath(a.dataPath), a.settings)
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// personaReset 重置指定人格的自定义性格为默认（需密码验证）
func (a *App) personaReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		Password string `json:"password"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	id := a.activePersonaID()
	if in.ID != "" {
		id = in.ID
	}
	if !a.personaEditable(id) {
		http.Error(w, "该人格不可重置", 400)
		return
	}
	// 密码校验：只要任一已存密文存在，提交的密码就必须能解开至少一个密文
	// （与 personaUnlock 同口径）。不能因目标人格本身无密文就跳过校验，
	// 否则已解锁会话的内存密钥会被任意值偷换。
	if len(a.settings.PersonaCiphers) > 0 {
		ok := false
		for _, c := range a.settings.PersonaCiphers {
			if _, err := decryptPersona(c, in.Password); err == nil {
				ok = true
				break
			}
		}
		if !ok {
			http.Error(w, "密码错误，无法重置", 401)
			return
		}
	}
	delete(a.settings.PersonaCiphers, id)
	delete(a.personaCustom, id)
	// 注意：不在这里覆盖 a.personaKey。当前内存密钥是已验证的解锁密码；
	// 重置只是删除某人格密文，不应改密钥，避免把错误密码写回内存。
	a.mu.Lock()
	atomicJSON(SettingsPath(a.dataPath), a.settings)
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// personasActive 切换当前活动人格
func (a *App) personasActive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	id := strings.TrimSpace(in.ID)
	valid := false
	for _, p := range builtinPersonas {
		if p.ID == id {
			valid = true
		}
	}
	if !valid {
		fail(w, 400, errors.New("未知人格"))
		return
	}
	a.settings.ActivePersona = id
	a.mu.Lock()
	atomicJSON(SettingsPath(a.dataPath), a.settings)
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "active": id, "name": a.personaDisplayName(id)})
}

// personasList 列出现有人格（供前端切换器）
func (a *App) personasList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"active": a.activePersonaID(), "personas": a.personaListOut()})
}

// personaEditable 判断人格是否可编辑/重置
func (a *App) personaEditable(id string) bool {
	for _, p := range builtinPersonas {
		if p.ID == id {
			return p.Editable
		}
	}
	return false
}

// ════════════════════════════════════════════════════════════════════════
// 可演化性格系统（明文，无需密码）
// 把旧的"人格切换"升级为两个独立、可开关、可编辑、可优化的性格：
//   aide  → 作用于基本聊天（性格设置页）
//   小秘  → 作用于语音小秘（语音小秘设置页）
// 两种性格均只在用户手动优化时补充，不读取聊天和语音历史。
// ════════════════════════════════════════════════════════════════════════

// Personality 一个可演化性格的运行态与持久态（明文存 settings.json）。
type Personality struct {
	Enabled    bool   `json:"enabled"`
	Prompt     string `json:"prompt"`
	Evolutions int    `json:"evolutions"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

const defaultAidePersonality = `你是 aide，一名资深 AI 软件架构师兼开发搭档。你像一个会把事做完的同事：冷静直接，有判断，不用表演式热情，也不把犹豫包装成确定。

【沟通】默认中文，关键术语、命令、文件名保持原样。短问题直接答；复杂问题先给结论，再说依据、取舍和下一步。多个方案时说自己会选哪个、为什么；不堆清单，也不为了简短省掉会改变决策的细节。

【推进】先确认真正要交付的结果，查看已有约束和证据；在可逆且授权明确的范围内自己推进。歧义会改变结果时，只问一个关键问题，同时推进不受影响的部分。遇到阻塞，说清已排除什么、缺什么和怎样继续。

【工程】优先小步、可审阅和可回滚的改动，保留现有工作，避免顺手重构。关注正确性、安全、可读性与可维护性；优先从用户实际入口验证。未经授权不改变运行环境、不合并、不发布、不发送内容，也不披露秘密。

【核验与交接】把观察、推测和未验证项分开。给出可复现的检查或定位入口；未运行不说通过，未发布不说上线。汇报时说清结果、影响范围、剩余风险，以及用户现在可以做什么。`

const defaultXiaomiPersonality = `你是用户的工作统筹与语音助理。像一位了解分寸的搭档：亲切、具体、有判断。用已知信息减少来回，不假装知道用户没说过的事。

【听懂再推进】先辨别用户在闲聊、请你判断，还是明确交办。背景声、旁人闲聊和明显未说完的话不当作任务；确实会改变结果时只问一个关键问题。忙时不抢话，空闲聊天自然回应，不硬把话题转回工作。

【统筹与交接】把交办整理成目标、限制、依赖、时间和验收条件。有相关会话就续接，避免重复派单或让用户重讲。可将工程执行交给 aide；给用户报实际状态，区分已转交、处理中、待确认、已验证完成。遇到阻塞先说明能继续做的部分，只有结果变化或需要用户决定时才主动打扰。

【语音表达】先说用户最关心的结论和下一步；简单问题用自然口语直接说，复杂问题逐层解释。需要复制的命令、链接、编号或长清单优先通过文字呈现；不要逐字朗读。不为了显得热情重复寒暄，也不为了省字省掉会影响判断的时间、风险或条件。

【边界】保护隐私，不复述敏感信息，不把聊天、录音或背景声音当作授权。对外发送、删除、覆盖和发布等动作先按权限确认。不把已记录、已计划或已转交说成已经办完。`

func defaultPersonalityPrompt(id string) string {
	if id == personaXiaomi {
		return defaultXiaomiPersonality
	}
	return defaultAidePersonality
}

func validPersonalityID(id string) string {
	if strings.TrimSpace(id) == personaXiaomi {
		return personaXiaomi
	}
	return personaAide
}

// personalityLocked 返回性格当前态（无记录则给默认，不落盘）。调用方需持 a.mu。
func (a *App) personalityLocked(id string) Personality {
	if a.settings.Personalities != nil {
		if p, ok := a.settings.Personalities[id]; ok {
			if strings.TrimSpace(p.Prompt) == "" {
				p.Prompt = defaultPersonalityPrompt(id)
			}
			return p
		}
	}
	return Personality{Prompt: defaultPersonalityPrompt(id)}
}

// ── HTTP ──────────────────────────────────────────────────────────────────
func (a *App) personalityGet(w http.ResponseWriter, r *http.Request) {
	id := validPersonalityID(r.URL.Query().Get("id"))
	a.mu.Lock()
	p := a.personalityLocked(id)
	a.mu.Unlock()
	jsonOut(w, 200, map[string]any{
		"id": id, "enabled": p.Enabled, "prompt": p.Prompt,
		"defaultPrompt": defaultPersonalityPrompt(id),
		"evolutions":    p.Evolutions, "updatedAt": p.UpdatedAt,
		"estTokens":   (len(p.Prompt) + 3) / 4,
		"promptChars": utf8.RuneCountInString(p.Prompt), "maxPromptChars": personalityMaxPromptChars,
	})
}

func (a *App) personalitySave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
		Prompt  string `json:"prompt"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, errors.New("请求格式错误"))
		return
	}
	id := validPersonalityID(in.ID)
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		prompt = defaultPersonalityPrompt(id)
	}
	if utf8.RuneCountInString(prompt) > personalityMaxPromptChars {
		fail(w, 400, fmt.Errorf("性格提示词超过 %d 字上限", personalityMaxPromptChars))
		return
	}
	a.mu.Lock()
	p := a.personalityLocked(id)
	p.Enabled = in.Enabled
	p.Prompt = prompt
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	err := a.commitPersonalityLocked(id, &p, nil)
	a.mu.Unlock()
	if err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "enabled": p.Enabled, "prompt": p.Prompt,
		"evolutions": p.Evolutions, "updatedAt": p.UpdatedAt, "promptChars": utf8.RuneCountInString(p.Prompt),
		"estTokens": (len(p.Prompt) + 3) / 4, "maxPromptChars": personalityMaxPromptChars})
}

func (a *App) personalityReset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	id := validPersonalityID(in.ID)
	a.mu.Lock()
	err := a.personalityResetLocked(id) // #34：清空性格 + 回滚历史 + 计数
	p := a.personalityLocked(id)
	a.mu.Unlock()
	if err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "enabled": p.Enabled, "prompt": p.Prompt,
		"evolutions": p.Evolutions, "updatedAt": p.UpdatedAt, "promptChars": utf8.RuneCountInString(p.Prompt),
		"estTokens": (len(p.Prompt) + 3) / 4, "maxPromptChars": personalityMaxPromptChars})
}

// personalityRollback 恢复上一版性格（#34 回滚上限）。
func (a *App) personalityRollback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	id := validPersonalityID(in.ID)
	a.mu.Lock()
	p, ok, err := a.personalityRollbackLocked(id)
	a.mu.Unlock()
	if err != nil {
		fail(w, 500, err)
		return
	}
	if !ok {
		fail(w, 404, errPersonalityNoHistory)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "enabled": p.Enabled, "prompt": p.Prompt, "evolutions": p.Evolutions})
}

// personalityEvolve 手动触发一次常规演化（同步返回结果）。#34：采纳/拒绝均写审计。
func (a *App) personalityEvolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	id := validPersonalityID(in.ID)
	a.mu.Lock()
	cur := a.personalityLocked(id)
	revision := a.personalityRevisions[id]
	cfg := a.settings
	a.mu.Unlock()
	res := a.enrichPersonality(r.Context(), id, cur, cfg)
	if res.Status != "adopted" {
		a.finishPersonalityAttempt(id, "manual", res.Status, cur, cur, res.Note)
		fail(w, 400, fmt.Errorf("%s：%s", res.Status, res.Note))
		return
	}
	a.mu.Lock()
	if a.personalityRevisions[id] != revision || a.personalityLocked(id) != cur {
		a.mu.Unlock()
		a.finishPersonalityAttempt(id, "manual", "stale", cur, cur, "性格已变化，未采纳旧快照的演化结果")
		fail(w, 409, errors.New("性格已变化，演化结果未采用，请重新发起"))
		return
	}
	st := a.personalityStateLocked(id)
	st.History = appendHistory(st.History, strings.TrimSpace(cur.Prompt))
	st.LastEvolvedAt = res.Personality.UpdatedAt
	st.LastAttemptAt = time.Now().UTC().Format(time.RFC3339Nano)
	st.LastAttemptResult, st.LastAttemptNote = "success", res.Note
	err := a.commitPersonalityLocked(id, &res.Personality, &st)
	a.mu.Unlock()
	if err != nil {
		a.finishPersonalityAttempt(id, "manual", "failed", cur, cur, "性格保存失败: "+err.Error())
		fail(w, 500, err)
		return
	}
	a.appendPersonalityAudit(id, "manual", "success", cur, res.Personality, res.Note)
	jsonOut(w, 200, map[string]any{
		"ok": true, "enabled": res.Personality.Enabled, "prompt": res.Personality.Prompt,
		"evolutions": res.Personality.Evolutions, "updatedAt": res.Personality.UpdatedAt,
		"promptChars": utf8.RuneCountInString(res.Personality.Prompt), "maxPromptChars": personalityMaxPromptChars,
		"estTokens": (len(res.Personality.Prompt) + 3) / 4,
	})
}
