import { useEffect, useState } from 'react'
import { call, callRaw } from '../relay'
import { Card, Empty, btnStyle, inputStyle, primaryBtnStyle } from './ui'
import type { DiscoveredAuth, OAuthSessionView, PrivacyConfig, RoutingGroup } from '../shared/types'

type Upstream = {
  id: string; name: string; baseURL: string; apiKey: string
  model: string; kind: string; enabled: boolean
  // 账号池字段：一个模型可以挂多条上游，靠 weight / maxConcurrent / models 决定怎么路由。
  models?: string[]
  modelMap?: Record<string, string>
  group?: string
  weight?: number
  maxConcurrent?: number
  quotaLimitTokens?: number
  quotaLimitUsd?: number
  authSource?: string
  authExpiresAt?: number
}

const emptyDraft = {
  name: '', model: '', baseURL: '', apiKey: '', kind: 'openai',
  models: '', modelMap: '', group: '', weight: '', maxConcurrent: '',
  quotaLimitTokens: '', quotaLimitUsd: ''
}

const parseModels = (s: string): string[] =>
  s.split(/[,，\s]+/).map((x) => x.trim()).filter(Boolean)

const parseModelMap = (s: string): Record<string, string> | undefined => {
  const out: Record<string, string> = {}
  for (const part of s.split(/[,，\n]+/)) {
    const idx = part.indexOf('=')
    if (idx <= 0) continue
    const k = part.slice(0, idx).trim()
    const v = part.slice(idx + 1).trim()
    if (k && v) out[k] = v
  }
  return Object.keys(out).length ? out : undefined
}

const formatModelMap = (m?: Record<string, string>): string =>
  m ? Object.entries(m).map(([k, v]) => `${k}=${v}`).join(', ') : ''

export default function Settings() {
  const [config, setConfig] = useState<any>(null)
  const [draft, setDraft] = useState({ ...emptyDraft })
  const [message, setMessage] = useState('')
  const [auths, setAuths] = useState<DiscoveredAuth[]>([])
  const [authLoading, setAuthLoading] = useState(false)
  const [oauthSess, setOauthSess] = useState<OAuthSessionView | null>(null)
  const [oauthCodeInput, setOauthCodeInput] = useState('')
  const [showCustomOAuth, setShowCustomOAuth] = useState(false)
  const [customOAuth, setCustomOAuth] = useState({
    label: 'Custom OAuth', providerKind: 'openai', baseURL: '', authUrl: '', tokenUrl: '', clientId: '', scopes: 'openid profile'
  })
  const [groupDraft, setGroupDraft] = useState<{
    name: string; pattern: string; strategy: RoutingGroup['strategy']; targetsText: string
  }>({ name: '', pattern: 'claude-*', strategy: 'priority', targetsText: '' })

  const load = () => call('GetConfig').then((c) => setConfig(c || { port: 8790, apiKey: '****', upstreams: [], rateUsdCny: 7.2 }))
  const scanAuths = async () => {
    setAuthLoading(true)
    try {
      const list = await window.api.gwDiscoverAuths()
      setAuths(list || [])
    } catch {
      setAuths([])
    } finally {
      setAuthLoading(false)
    }
  }
  useEffect(() => { load(); void scanAuths() }, [])

  useEffect(() => {
    if (!oauthSess || oauthSess.status !== 'pending') return
    const timer = setInterval(() => {
      void window.api.gwOAuthStatus(oauthSess.sessionId).then((st) => {
        if (!st) return
        setOauthSess(st)
        if (st.status === 'completed') {
          setMessage(`已通过 ${st.label} 完成 OAuth 登录并加入账号池`)
          load()
          void scanAuths()
        }
      })
    }, 1500)
    return () => clearInterval(timer)
  }, [oauthSess])

  const startOAuth = async (provider: string, extra?: Record<string, any>) => {
    const res = await window.api.gwOAuthStart({ provider, ...(extra || {}) })
    if (res) {
      setOauthSess(res)
      setOauthCodeInput('')
      if (!res.ok && res.error) setMessage(res.error)
    }
  }

  const updateUpstreams = (list: Upstream[]) => setConfig({ ...config, upstreams: list })
  const patch = (index: number, key: keyof Upstream, value: any) =>
    updateUpstreams((config.upstreams || []).map((u: Upstream, j: number) => (j === index ? { ...u, [key]: value } : u)))

  const add = () => {
    if (!draft.model.trim() || !draft.baseURL.trim()) {
      setMessage('模型 ID 与 Base URL 不能为空')
      return
    }
    updateUpstreams([...(config.upstreams || []), {
      id: '', name: draft.name.trim() || draft.model.trim(), model: draft.model.trim(),
      baseURL: draft.baseURL.trim(), apiKey: draft.apiKey.trim(), kind: draft.kind, enabled: true,
      models: parseModels(draft.models), modelMap: parseModelMap(draft.modelMap), group: draft.group.trim(),
      weight: Number(draft.weight) || 0, maxConcurrent: Number(draft.maxConcurrent) || 0,
      quotaLimitTokens: Number(draft.quotaLimitTokens) || 0, quotaLimitUsd: Number(draft.quotaLimitUsd) || 0
    }])
    setDraft({ ...emptyDraft })
    setMessage('')
  }

  const save = async () => {
    const next = {
      ...config,
      port: Number(config.port) || 8790,
      rateUsdCny: Number(config.rateUsdCny) || 7.2
    }
    const res = await call<any>('SaveConfig', JSON.stringify(next))
    setMessage(res?.ok ? '已保存，网关已按新配置运行' : `保存失败：${res?.error || 'Wails 绑定不可用'}`)
    await load()
  }

  if (!config) return <Empty>加载中…</Empty>
  const ups: Upstream[] = config.upstreams || []

  return (
    <div>
      <Card title="网关" extra="OpenAI 兼容 · 仅监听 127.0.0.1">
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 14 }}>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>端口
            <input type="number" style={{ ...inputStyle, marginTop: 6 }} value={config.port}
              onChange={(e) => setConfig({ ...config, port: Number(e.target.value) })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>汇率 (CNY/USD)
            <input type="number" step="0.01" style={{ ...inputStyle, marginTop: 6 }} value={config.rateUsdCny}
              onChange={(e) => setConfig({ ...config, rateUsdCny: Number(e.target.value) })} />
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>API Key
            <div style={{ display: 'flex', gap: 8, marginTop: 6 }}>
              <input readOnly style={inputStyle} value={config.apiKey} />
              <button style={btnStyle} onClick={async () => {
                const key = await callRaw('RevealKey')
                if (key) setConfig({ ...config, apiKey: key })
              }}>显示</button>
              <button style={btnStyle} onClick={async () => {
                const key = await callRaw('RevealKey')
                if (key && navigator.clipboard) await navigator.clipboard.writeText(key)
              }}>复制</button>
              <button style={btnStyle} onClick={async () => {
                const key = await callRaw('RegenerateKey')
                if (key) setConfig({ ...config, apiKey: key })
              }}>重新生成</button>
            </div>
          </label>
        </div>
        <div style={{ background: 'var(--panel-2)', borderRadius: 8, padding: '10px 12px', marginTop: 14, fontSize: 11.5, color: 'var(--muted)' }}>
          <div style={{ marginBottom: 6 }}>
            本地多协议统一入口（全协议双向互转 · 切换端口会立即重启网关）：
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(230px, 1fr))', gap: 6 }}>
            {[
              { label: 'OpenAI Chat', url: `http://127.0.0.1:${config.port}/v1` },
              { label: 'Anthropic Messages', url: `http://127.0.0.1:${config.port}` },
              { label: 'OpenAI Responses', url: `http://127.0.0.1:${config.port}/v1/responses` },
              { label: 'Gemini Native', url: `http://127.0.0.1:${config.port}/v1beta` },
              { label: 'MCP Hub', url: `http://127.0.0.1:${config.port}/mcp` }
            ].map((ep) => (
              <div key={ep.label} style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 6, background: 'var(--panel)', border: '1px solid var(--border)', borderRadius: 6, padding: '4px 8px' }}>
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  <strong>{ep.label}:</strong> <code style={{ color: 'var(--accent)' }}>{ep.url}</code>
                </span>
                <button style={{ ...btnStyle, padding: '2px 7px', fontSize: 11 }} onClick={() => { void navigator.clipboard.writeText(ep.url); setMessage(`已复制 ${ep.label} 地址`) }}>复制</button>
              </div>
            ))}
          </div>
        </div>
      </Card>

      <Card title="上游账号池" extra="同一模型可挂多个账号，429/5xx 自动换号重试">
        {ups.length ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8, marginBottom: 16 }}>
            {ups.map((u, i) => (
              <div key={i} style={{ display: 'grid', gridTemplateColumns: '1.4fr 1.8fr 1fr 0.7fr 0.7fr auto', gap: 10,
                alignItems: 'center', background: 'var(--panel-2)', border: '1px solid var(--border)',
                borderRadius: 9, padding: '10px 12px', fontSize: 12 }}>
                <div style={{ minWidth: 0 }}>
                  <div style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis' }}>{u.name || u.model}</div>
                  <div style={{ color: 'var(--muted)', fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {u.model || '通配'} · {u.kind || 'openai'}
                    {u.authSource ? ` · OAuth:${u.authSource}` : ''}
                    {formatModelMap(u.modelMap) ? ` · 映射:${formatModelMap(u.modelMap)}` : ''}
                  </div>
                  <div style={{ color: 'var(--muted)', fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={u.baseURL}>
                    {u.baseURL}
                  </div>
                </div>
                <input
                  style={{ ...inputStyle, fontSize: 11.5 }}
                  placeholder="模型列表（逗号分隔，留空用上面的模型）"
                  value={(u.models || []).join(', ')}
                  onChange={(e) => patch(i, 'models', parseModels(e.target.value))}
                />
                <input
                  style={{ ...inputStyle, fontSize: 11.5 }}
                  placeholder="分组"
                  value={u.group || ''}
                  onChange={(e) => patch(i, 'group', e.target.value)}
                />
                <input
                  type="number"
                  title="权重：越大越优先"
                  style={{ ...inputStyle, fontSize: 11.5 }}
                  placeholder="权重"
                  value={u.weight || ''}
                  onChange={(e) => patch(i, 'weight', Number(e.target.value) || 0)}
                />
                <input
                  type="number"
                  title="并发上限：0 表示不限"
                  style={{ ...inputStyle, fontSize: 11.5 }}
                  placeholder="并发"
                  value={u.maxConcurrent || ''}
                  onChange={(e) => patch(i, 'maxConcurrent', Number(e.target.value) || 0)}
                />
                <button style={{ ...btnStyle, color: 'var(--bad)' }}
                  onClick={() => updateUpstreams(ups.filter((_, j) => j !== i))}>删除</button>
              </div>
            ))}
          </div>
        ) : <Empty>尚未配置上游模型，添加后即可通过网关转发</Empty>}

        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 14,
          borderTop: '1px solid var(--border)', paddingTop: 16 }}>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>名称
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 DeepSeek" value={draft.name}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>模型 ID
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="deepseek-chat" value={draft.model}
              onChange={(e) => setDraft({ ...draft, model: e.target.value })} />
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>协议
            <select style={{ ...inputStyle, marginTop: 6 }} value={draft.kind}
              onChange={(e) => setDraft({ ...draft, kind: e.target.value })}>
              <option value="openai">OpenAI 兼容（/v1/chat/completions）</option>
              <option value="anthropic">Anthropic（/v1/messages）</option>
              <option value="openai-responses">OpenAI Responses（/v1/responses）</option>
              <option value="gemini">Google Gemini（/v1beta/models）</option>
            </select>
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>Base URL
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="https://api.example.com/v1" value={draft.baseURL}
              onChange={(e) => setDraft({ ...draft, baseURL: e.target.value })} />
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>API Key
            <input type="password" style={{ ...inputStyle, marginTop: 6 }} placeholder="sk-..." value={draft.apiKey}
              onChange={(e) => setDraft({ ...draft, apiKey: e.target.value })} />
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>可服务模型（留空则只服务上面的模型 ID；多个用逗号分隔）
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="deepseek-chat, deepseek-reasoner" value={draft.models}
              onChange={(e) => setDraft({ ...draft, models: e.target.value })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>分组
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 DeepSeek" value={draft.group}
              onChange={(e) => setDraft({ ...draft, group: e.target.value })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>权重 / 并发上限
            <div style={{ display: 'flex', gap: 8, marginTop: 6 }}>
              <input type="number" title="权重越大越优先" style={inputStyle} placeholder="权重" value={draft.weight}
                onChange={(e) => setDraft({ ...draft, weight: e.target.value })} />
              <input type="number" title="0 表示不限" style={inputStyle} placeholder="并发" value={draft.maxConcurrent}
                onChange={(e) => setDraft({ ...draft, maxConcurrent: e.target.value })} />
            </div>
          </label>
        <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>模型别名映射（可选，如 claude-sonnet=deepseek-chat, gpt-4o=qwen-max）
          <input style={{ ...inputStyle, marginTop: 6 }} placeholder="claude-sonnet=deepseek-chat" value={draft.modelMap}
            onChange={(e) => setDraft({ ...draft, modelMap: e.target.value })} />
        </label>
        <label style={{ fontSize: 12, color: 'var(--muted)' }}>日 Token 配额上限（0 表示不限）
          <input type="number" style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 2000000" value={draft.quotaLimitTokens}
            onChange={(e) => setDraft({ ...draft, quotaLimitTokens: e.target.value })} />
        </label>
        <label style={{ fontSize: 12, color: 'var(--muted)' }}>日金额上限 USD（0 表示不限）
          <input type="number" step="0.01" style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 5.0" value={draft.quotaLimitUsd}
            onChange={(e) => setDraft({ ...draft, quotaLimitUsd: e.target.value })} />
        </label>
        </div>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10, marginTop: 16 }}>
          {message && <span style={{ color: (message.startsWith('已') || message.startsWith('探测完成')) ? 'var(--ok)' : 'var(--bad)', fontSize: 12, alignSelf: 'center' }}>{message}</span>}
          <button style={btnStyle} onClick={add}>添加上游</button>
          <button style={primaryBtnStyle} onClick={save}>保存设置</button>
        </div>
      </Card>

      <Card title="OAuth 订阅池 · 交互式登录 / 自动续期 / 额度探测" extra="PKCE 浏览器登录 · Device Flow · 自动发现本机 CLI 凭证">
        <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'center', gap: 8, marginBottom: 12 }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            <button style={primaryBtnStyle} onClick={() => void startOAuth('anthropic')}>+ 登录 Claude</button>
            <button style={primaryBtnStyle} onClick={() => void startOAuth('openai')}>+ 登录 Codex / OpenAI</button>
            <button style={btnStyle} onClick={() => void startOAuth('gemini')}>+ 登录 Gemini OAuth</button>
            <button style={btnStyle} onClick={() => void startOAuth('github-copilot')}>+ GitHub Copilot (设备码)</button>
            <button style={btnStyle} onClick={() => setShowCustomOAuth((v) => !v)}>自定义 OAuth PKCE</button>
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            <button style={btnStyle} onClick={async () => {
              const res = await window.api.gwRefreshAuths()
              setMessage(`已刷新凭证（更新 ${res?.refreshed || 0} 项）`)
              load(); void scanAuths()
            }}>刷新全部凭证</button>
            <button style={btnStyle} onClick={async () => {
              const res = await window.api.gwProbeAccounts('')
              const okCnt = (res || []).filter((r) => r.ok).length
              setMessage(`探测完成：${okCnt}/${(res || []).length} 个账号连通正常`)
            }}>探测全部账号额度</button>
            <button style={btnStyle} onClick={() => void scanAuths()} disabled={authLoading}>
              {authLoading ? '扫描中…' : '重新扫描本机凭证'}
            </button>
          </div>
        </div>

        {showCustomOAuth && (
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 8, background: 'var(--panel-2)', border: '1px solid var(--border)', borderRadius: 9, padding: 10, marginBottom: 12, fontSize: 12 }}>
            <input style={inputStyle} placeholder="显示名称" value={customOAuth.label} onChange={(e) => setCustomOAuth({ ...customOAuth, label: e.target.value })} />
            <select style={inputStyle} value={customOAuth.providerKind} onChange={(e) => setCustomOAuth({ ...customOAuth, providerKind: e.target.value })}>
              <option value="openai">openai</option>
              <option value="anthropic">anthropic</option>
              <option value="openai-responses">openai-responses</option>
              <option value="gemini">gemini</option>
            </select>
            <input style={inputStyle} placeholder="Base URL (如 https://api.example.com/v1)" value={customOAuth.baseURL} onChange={(e) => setCustomOAuth({ ...customOAuth, baseURL: e.target.value })} />
            <input style={inputStyle} placeholder="Auth URL (https://.../authorize)" value={customOAuth.authUrl} onChange={(e) => setCustomOAuth({ ...customOAuth, authUrl: e.target.value })} />
            <input style={inputStyle} placeholder="Token URL (https://.../token)" value={customOAuth.tokenUrl} onChange={(e) => setCustomOAuth({ ...customOAuth, tokenUrl: e.target.value })} />
            <input style={inputStyle} placeholder="Client ID" value={customOAuth.clientId} onChange={(e) => setCustomOAuth({ ...customOAuth, clientId: e.target.value })} />
            <div style={{ gridColumn: '1 / -1', display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button style={primaryBtnStyle} onClick={() => void startOAuth('custom', customOAuth)}>启动自定义 PKCE 登录</button>
            </div>
          </div>
        )}

        {oauthSess && (
          <div style={{ background: 'var(--panel-2)', border: '1px solid var(--accent)', borderRadius: 9, padding: '10px 12px', marginBottom: 12, fontSize: 12 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
              <strong>{oauthSess.label} · 状态: {oauthSess.status}</strong>
              <button style={{ ...btnStyle, padding: '2px 8px', fontSize: 11 }} onClick={async () => {
                await window.api.gwOAuthCancel(oauthSess.sessionId)
                setOauthSess(null)
              }}>关闭/取消</button>
            </div>
            {oauthSess.mode === 'device' && oauthSess.userCode && (
              <div style={{ marginTop: 6 }}>
                请在浏览器打开 <code style={{ color: 'var(--accent)' }}>{oauthSess.verificationUri}</code> 并输入设备码：
                <strong style={{ marginLeft: 8, fontSize: 14, color: 'var(--ok)' }}>{oauthSess.userCode}</strong>
              </div>
            )}
            {oauthSess.mode === 'pkce' && oauthSess.authUrl && oauthSess.status === 'pending' && (
              <div style={{ marginTop: 6 }}>
                <div style={{ color: 'var(--muted)', wordBreak: 'break-all' }}>
                  授权链接：<code style={{ color: 'var(--accent)' }}>{oauthSess.authUrl}</code>
                </div>
                <div style={{ display: 'flex', gap: 6, marginTop: 8 }}>
                  <input
                    style={{ ...inputStyle, flex: 1 }}
                    placeholder="无头/远程场景可在此粘贴完整回调 URL 或 code#state 手动完成"
                    value={oauthCodeInput}
                    onChange={(e) => setOauthCodeInput(e.target.value)}
                  />
                  <button style={primaryBtnStyle} onClick={async () => {
                    if (!oauthCodeInput.trim()) return
                    const res = await window.api.gwOAuthComplete(oauthSess.sessionId, oauthCodeInput.trim())
                    if (res) {
                      setOauthSess(res)
                      if (res.status === 'completed') {
                        setMessage(`已完成 ${res.label} 授权`)
                        load(); void scanAuths()
                      } else if (res.error) {
                        setMessage(res.error)
                      }
                    }
                  }}>提交授权码</button>
                </div>
              </div>
            )}
            {oauthSess.error && <div style={{ marginTop: 4, color: 'var(--bad)' }}>{oauthSess.error}</div>}
          </div>
        )}
        {auths.length === 0 ? (
          <div style={{ fontSize: 12, color: 'var(--muted)' }}>未扫描到本机凭证文件</div>
        ) : (
          <div style={{ display: 'grid', gap: 8 }}>
            {auths.map((a) => (
              <div key={a.sourceId} style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, background: 'var(--panel-2)', border: '1px solid var(--border)', borderRadius: 9, padding: '10px 12px', fontSize: 12 }}>
                <div style={{ minWidth: 0 }}>
                  <div style={{ fontWeight: 600 }}>
                    {a.label} <span style={{ fontWeight: 400, color: 'var(--muted)' }}>({a.providerKind})</span>
                    {a.accountHint && <span style={{ marginLeft: 8, color: 'var(--muted)', fontSize: 11 }}>{a.accountHint}</span>}
                  </div>
                  <div style={{ color: 'var(--muted)', fontSize: 11, marginTop: 2, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {a.detected ? `已检测 · ${a.tokenMasked || 'token'}${a.expired ? '（已过期）' : ''}` : '未登录'} · {a.filePath}
                  </div>
                </div>
                <div>
                  {a.alreadyImported ? (
                    <span style={{ color: 'var(--ok)', fontSize: 11.5, fontWeight: 600 }}>已导入账号池</span>
                  ) : a.detected ? (
                    <button style={primaryBtnStyle} onClick={async () => {
                      const res = await window.api.gwImportAuth(a.sourceId, '')
                      if (res?.ok) {
                        setMessage(`已导入 ${a.label} 到上游账号池`)
                        load()
                        void scanAuths()
                      } else {
                        setMessage(res?.error || '导入失败')
                      }
                    }}>一键导入</button>
                  ) : (
                    <span style={{ color: 'var(--muted)', fontSize: 11 }}>未检测到凭证</span>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      <Card title="路由组 & 模型映射 / Fallback 链" extra="按通配符拦截请求型号并路由至多账号故障转移链">
        {((config.groups || []) as RoutingGroup[]).length > 0 && (
          <div style={{ display: 'grid', gap: 8, marginBottom: 14 }}>
            {((config.groups || []) as RoutingGroup[]).map((g, gi) => (
              <div key={g.id || gi} style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, background: 'var(--panel-2)', border: '1px solid var(--border)', borderRadius: 9, padding: '9px 12px', fontSize: 12 }}>
                <div>
                  <div style={{ fontWeight: 600 }}>
                    {g.name} <code style={{ color: 'var(--accent)', marginLeft: 6 }}>{g.pattern}</code>
                    <span style={{ marginLeft: 8, color: 'var(--muted)', fontSize: 11 }}>策略: {g.strategy}</span>
                  </div>
                  <div style={{ color: 'var(--muted)', fontSize: 11, marginTop: 2 }}>
                    链路: {(g.targets || []).map((t) => `${t.group ? `group:${t.group}` : t.accountId}${t.targetModel ? ` -> ${t.targetModel}` : ''}`).join(' → ')}
                  </div>
                </div>
                <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
                  <label style={{ fontSize: 11.5, color: 'var(--muted)' }}>
                    <input type="checkbox" checked={g.enabled} onChange={(e) => {
                      const nextGroups = (config.groups || []).map((x: RoutingGroup, idx: number) => idx === gi ? { ...x, enabled: e.target.checked } : x)
                      setConfig({ ...config, groups: nextGroups })
                    }} /> 启用
                  </label>
                  <button style={btnStyle} onClick={() => {
                    const nextGroups = (config.groups || []).filter((_: RoutingGroup, idx: number) => idx !== gi)
                    setConfig({ ...config, groups: nextGroups })
                  }}>删除</button>
                </div>
              </div>
            ))}
          </div>
        )}
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 10 }}>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>路由组名称
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 Claude Fallback" value={groupDraft.name}
              onChange={(e) => setGroupDraft({ ...groupDraft, name: e.target.value })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>匹配模型通配符
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="claude-* / gpt-4*" value={groupDraft.pattern}
              onChange={(e) => setGroupDraft({ ...groupDraft, pattern: e.target.value })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>调度策略
            <select style={{ ...inputStyle, marginTop: 6 }} value={groupDraft.strategy}
              onChange={(e) => setGroupDraft({ ...groupDraft, strategy: e.target.value as RoutingGroup['strategy'] })}>
              <option value="priority">Priority（优先级故障转移）</option>
              <option value="round-robin">Round-Robin（轮询）</option>
              <option value="weighted">Weighted（加权）</option>
              <option value="quota-aware">Quota-Aware（按剩余额度优先）</option>
            </select>
          </label>
          <label style={{ gridColumn: '1 / -1', fontSize: 12, color: 'var(--muted)' }}>目标 Fallback 链（逗号分隔，支持 accountId@targetModel 或 group:分组名@targetModel）
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="up-1@claude-sonnet-4-5, up-2@deepseek-chat" value={groupDraft.targetsText}
              onChange={(e) => setGroupDraft({ ...groupDraft, targetsText: e.target.value })} />
          </label>
        </div>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 10, marginTop: 12 }}>
          <button style={btnStyle} onClick={() => {
            if (!groupDraft.name.trim() || !groupDraft.pattern.trim()) {
              setMessage('路由组名称与匹配通配符不能为空')
              return
            }
            const targets = groupDraft.targetsText.split(/[,，]+/).map((s) => s.trim()).filter(Boolean).map((seg) => {
              const at = seg.indexOf('@')
              const head = (at >= 0 ? seg.slice(0, at) : seg).trim()
              const targetModel = at >= 0 ? seg.slice(at + 1).trim() : ''
              if (head.startsWith('group:')) return { group: head.slice(6).trim(), ...(targetModel ? { targetModel } : {}) }
              return { accountId: head, ...(targetModel ? { targetModel } : {}) }
            })
            const nextGroup: RoutingGroup = {
              id: `grp-${Date.now().toString(36)}`,
              name: groupDraft.name.trim(),
              pattern: groupDraft.pattern.trim(),
              strategy: groupDraft.strategy,
              targets,
              enabled: true
            }
            setConfig({ ...config, groups: [...(config.groups || []), nextGroup] })
            setGroupDraft({ name: '', pattern: 'claude-*', strategy: 'priority', targetsText: '' })
          }}>添加路由组</button>
          <button style={primaryBtnStyle} onClick={save}>保存设置</button>
        </div>
      </Card>

      <Card title="Privacy Shield 脱敏护盾 & 会话粘性" extra="请求出站前替换敏感凭证并在响应流中无感还原">
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: 12, fontSize: 12.5 }}>
          <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input type="checkbox" checked={Boolean(config.privacy?.enabled)}
              onChange={(e) => setConfig({ ...config, privacy: { maskSecrets: true, maskPii: false, restoreInResponse: true, ...(config.privacy || {}), enabled: e.target.checked } as PrivacyConfig })} />
            启用网关脱敏护盾
          </label>
          <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input type="checkbox" checked={config.privacy?.maskSecrets ?? true}
              onChange={(e) => setConfig({ ...config, privacy: { enabled: false, maskPii: false, restoreInResponse: true, ...(config.privacy || {}), maskSecrets: e.target.checked } as PrivacyConfig })} />
            拦截 API Key / Token / 私钥
          </label>
          <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input type="checkbox" checked={Boolean(config.privacy?.maskPii)}
              onChange={(e) => setConfig({ ...config, privacy: { enabled: false, maskSecrets: true, restoreInResponse: true, ...(config.privacy || {}), maskPii: e.target.checked } as PrivacyConfig })} />
            拦截手机号 / 邮箱等 PII
          </label>
          <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <input type="checkbox" checked={config.privacy?.restoreInResponse ?? true}
              onChange={(e) => setConfig({ ...config, privacy: { enabled: false, maskSecrets: true, maskPii: false, ...(config.privacy || {}), restoreInResponse: e.target.checked } as PrivacyConfig })} />
            响应流式自动还原占位符
          </label>
        </div>
        <div style={{ display: 'grid', gridTemplateColumns: '2fr 1fr 1fr', gap: 10, marginTop: 12 }}>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>自定义脱敏正则（每行一条或逗号分隔）
            <input style={{ ...inputStyle, marginTop: 6 }} placeholder="例如 INTERNAL_[A-Z0-9]{8}"
              value={(config.privacy?.customPatterns || []).join(', ')}
              onChange={(e) => setConfig({
                ...config,
                privacy: {
                  enabled: false, maskSecrets: true, maskPii: false, restoreInResponse: true,
                  ...(config.privacy || {}),
                  customPatterns: e.target.value.split(/[,，\n]+/).map((s) => s.trim()).filter(Boolean)
                } as PrivacyConfig
              })} />
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)', display: 'flex', alignItems: 'center', gap: 8, paddingTop: 22 }}>
            <input type="checkbox" checked={config.sessionAffinity ?? true}
              onChange={(e) => setConfig({ ...config, sessionAffinity: e.target.checked })} />
            启用会话粘性 (Prompt Cache 亲和)
          </label>
          <label style={{ fontSize: 12, color: 'var(--muted)' }}>粘性 TTL（秒）
            <input type="number" style={{ ...inputStyle, marginTop: 6 }} value={config.affinityTtlSec ?? 300}
              onChange={(e) => setConfig({ ...config, affinityTtlSec: Number(e.target.value) })} />
          </label>
        </div>
        <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 14 }}>
          <button style={primaryBtnStyle} onClick={save}>保存设置</button>
        </div>
      </Card>
    </div>
  )
}
