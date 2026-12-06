# 通义千问 Token Plan 接入

## 配置

1. 打开“模型设置”，添加“通义千问 Token Plan（个人版 / 团队版）”提供商。
2. 保留预设 Base URL：`https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1`。
3. 添加 Token Plan 控制台签发的 `sk-sp-` 专属密钥。
4. 点击“自动获取模型”，或按账号套餐实际支持的模型手工添加模型 ID，然后选择模型并保存。

Token Plan、Coding Plan 和阿里云百炼按量付费使用相互隔离的密钥与地址，不可混用。按量付费地址为 `https://dashscope.aliyuncs.com/compatible-mode/v1`，Coding Plan 地址为 `https://coding.dashscope.aliyuncs.com/v1`。配置入口不代表账号已开通套餐或某个模型；先用短请求验证实际连接。

官方说明：[Token Plan 快速开始](https://help.aliyun.com/zh/model-studio/token-plan-quickstart)。

## Aide 适配行为

- 使用现有 OpenAI Chat Completions 请求链路和 Qwen 请求参数适配，不新增一套传输协议。
- 沿用现有加密 SecretVault 保存密钥；密钥仅作为对应提供商的 Bearer 认证头，不进入聊天正文、日志或错误提示。
- 模型发现通过 `GET {baseURL}/models`，不自动跟随重定向；可用模型以账号套餐和上游返回为准，不硬编码完整模型清单。
- 套餐端点不匹配按量工作区计价目录。余额区域提示到百炼控制台查看套餐额度，不把未知额度显示为零。
- 非流式、流式和模型发现遇到 401 或 403 时，提示检查 `sk-sp-` 密钥、专属 Base URL 以及计费通道是否混用。该引导只匹配官方 HTTPS Token Plan 主机，不匹配相似伪造主机。

## 验证边界

本地测试使用伪密钥和模拟上游，验证三条请求链路的鉴权错误、密钥脱敏和异常主机排除。没有真实套餐密钥时，不声明已验证真实 Credits、套餐额度或具体模型可用性。
