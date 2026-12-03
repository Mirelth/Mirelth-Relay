import { useEffect, useState } from 'react'
import { CheckCircle2, ChevronDown, ChevronRight, CircleDashed, MinusCircle, Plus, Send, Server, Trash2, Wrench, XCircle } from 'lucide-react'
import type { AgentInfo, LibraryMCP, LibraryState, McpServer, McpStatus, MemoryEntry } from '@shared/types'
import { useRefresh } from '../components/Layout'
import { relativeTime } from '../lib/format'
import { call } from '../relay'

const STATUS_META: Record<McpStatus, { label: string; color: string; bg: string; icon: typeof CheckCircle2 }> = {
  online: { label: '在线', color: 'var(--ok)', bg: 'color-mix(in srgb, var(--ok) 18%, transparent)', icon: CheckCircle2 },
  offline: { label: '离线', color: 'var(--bad)', bg: 'color-mix(in srgb, var(--bad) 18%, transparent)', icon: XCircle },
  unverified: { label: '未验证', color: 'var(--warn)', bg: 'color-mix(in srgb, var(--warn) 18%, transparent)', icon: CircleDashed },
  disabled: { label: '已禁用', color: 'var(--muted)', bg: 'color-mix(in srgb, var(--muted) 18%, transparent)', icon: MinusCircle }
}

export default function Mcp() {
  const [servers, setServers] = useState<McpServer[]>([])
  const [agents, setAgents] = useState<AgentInfo[]>([])
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const [checking, setChecking] = useState(false)
  const [library, setLibrary] = useState<LibraryState>({ sharedMcp: [], sharedInstructions: '' })
  const [memories, setMemories] = useState<MemoryEntry[]>([])
  const [gwPort, setGwPort] = useState<number>(8790)
  const [mcpDraft, setMcpDraft] = useState<{ name: string; transport: 'http' | 'stdio'; target: string }>({
    name: '', transport: 'http', target: ''
  })
  const [hubMsg, setHubMsg] = useState('')
  const { refreshTick } = useRefresh()

  const loadHub = async (): Promise<void> => {
    const [lib, mem, cfg] = await Promise.all([
      window.api.libraryGet().catch(() => ({ sharedMcp: [], sharedInstructions: '' })),
      window.api.memoryList('').catch(() => []),
      call<any>('GetConfig').catch(() => null)
    ])
    setLibrary(lib || { sharedMcp: [], sharedInstructions: '' })
    setMemories(mem || [])
    if (cfg?.port) setGwPort(Number(cfg.port) || 8790)
  }

  useEffect(() => {
    void window.api.listMcp().then(setServers)
    void window.api.scanAgents().then(setAgents)
    void loadHub()
  }, [refreshTick])

  const agentMap = new Map(agents.map((a) => [a.id, a]))
  const groups = new Map<string, McpServer[]>()
  for (const s of servers) {
    if (!groups.has(s.agentId)) groups.set(s.agentId, [])
    groups.get(s.agentId)!.push(s)
  }

  const checkAll = (): void => {
    setChecking(true)
    void window.api
      .checkAllMcp()
      .then(setServers)
      .finally(() => setChecking(false))
  }

  const toggle = (id: string): void => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  return (
    <div className="space-y-4">
      <div className="card space-y-4 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="flex items-center gap-2 font-medium">
              <Server size={15} style={{ color: 'var(--accent)' }} />
              Relay 统一 MCP Hub & 跨智能体同步
            </div>
            <div className="mt-0.5 text-xs" style={{ color: 'var(--muted)' }}>
              本地集中端点：<code style={{ color: 'var(--accent)' }}>http://127.0.0.1:{gwPort}/mcp</code>
              （内置跨 Agent 记忆工具 <code>relay_memory_*</code> 与网关状态工具 <code>relay_gateway_status</code>）
            </div>
          </div>
          <div className="flex items-center gap-2">
            {hubMsg && (
              <span className="text-xs" style={{ color: 'var(--ok)' }}>
                {hubMsg}
              </span>
            )}
            <button
              className="btn btn-primary"
              onClick={async () => {
                const res = await window.api.libraryWireHub([])
                const okCount = (res || []).filter((r) => r.ok).length
                setHubMsg(`已将 Relay MCP Hub 写入 ${okCount}/${(res || []).length} 个已检测智能体`)
                void window.api.listMcp().then(setServers)
              }}
            >
              <Send size={13} />
              一键下发 Relay Hub 到所有智能体
            </button>
          </div>
        </div>

        <div className="grid gap-3 md:grid-cols-2">
          <div className="rounded-lg border p-3" style={{ borderColor: 'var(--border)', background: 'var(--panel-2)' }}>
            <div className="mb-2 text-xs font-medium">共享 MCP 模板库 ({library.sharedMcp?.length || 0})</div>
            <div className="mb-2 flex gap-2">
              <input
                className="input flex-1 text-xs"
                placeholder="MCP 名称 (如 github)"
                value={mcpDraft.name}
                onChange={(e) => setMcpDraft({ ...mcpDraft, name: e.target.value })}
              />
              <select
                className="input w-24 text-xs"
                value={mcpDraft.transport}
                onChange={(e) => setMcpDraft({ ...mcpDraft, transport: e.target.value as 'http' | 'stdio' })}
              >
                <option value="http">http</option>
                <option value="stdio">stdio</option>
              </select>
              <input
                className="input flex-1 text-xs"
                placeholder={mcpDraft.transport === 'http' ? 'https://...' : 'npx -y ...'}
                value={mcpDraft.target}
                onChange={(e) => setMcpDraft({ ...mcpDraft, target: e.target.value })}
              />
              <button
                className="btn text-xs"
                onClick={async () => {
                  if (!mcpDraft.name.trim() || !mcpDraft.target.trim()) return
                  const item: LibraryMCP = {
                    name: mcpDraft.name.trim(),
                    transport: mcpDraft.transport,
                    enabled: true,
                    ...(mcpDraft.transport === 'http'
                      ? { endpoint: mcpDraft.target.trim() }
                      : { command: mcpDraft.target.trim().split(/\s+/)[0], args: mcpDraft.target.trim().split(/\s+/).slice(1) })
                  }
                  const res = await window.api.librarySaveMcp(item)
                  if (res?.ok && res.library) setLibrary(res.library)
                  else void loadHub()
                  setMcpDraft({ name: '', transport: 'http', target: '' })
                  setHubMsg(`已保存模板 ${item.name}`)
                }}
              >
                <Plus size={12} /> 添加
              </button>
            </div>
            <div className="space-y-1.5">
              {(library.sharedMcp || []).map((m) => (
                <div key={m.name} className="flex items-center justify-between gap-2 rounded px-2 py-1.5 text-xs" style={{ background: 'var(--panel)' }}>
                  <div className="min-w-0 truncate">
                    <span className="font-medium">{m.name}</span>{' '}
                    <span style={{ color: 'var(--muted)' }}>
                      [{m.transport}] {m.endpoint || [m.command, ...(m.args || [])].join(' ')}
                    </span>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <button
                      className="btn px-2 py-0.5 text-xs"
                      onClick={async () => {
                        const res = await window.api.librarySyncMcp(m, [])
                        const okCount = (res || []).filter((r) => r.ok).length
                        setHubMsg(`已同步 ${m.name} 至 ${okCount} 个智能体`)
                        void window.api.listMcp().then(setServers)
                      }}
                    >
                      下发
                    </button>
                    <button
                      className="btn px-1.5 py-0.5 text-xs"
                      onClick={async () => {
                        const res = await window.api.libraryDeleteMcp(m.name)
                        if (res?.ok && res.library) setLibrary(res.library)
                        else void loadHub()
                      }}
                    >
                      <Trash2 size={11} />
                    </button>
                  </div>
                </div>
              ))}
              {(library.sharedMcp || []).length === 0 && (
                <div className="text-xs" style={{ color: 'var(--muted)' }}>暂无共享模板，可直接添加并一键下发到 Claude/Codex/Cursor/Gemini</div>
              )}
            </div>
          </div>

          <div className="rounded-lg border p-3" style={{ borderColor: 'var(--border)', background: 'var(--panel-2)' }}>
            <div className="mb-2 text-xs font-medium">跨 Agent 共享记忆 ({memories.length})</div>
            <div className="max-h-40 space-y-1.5 overflow-y-auto">
              {memories.map((mem) => (
                <div key={mem.key} className="flex items-start justify-between gap-2 rounded px-2 py-1.5 text-xs" style={{ background: 'var(--panel)' }}>
                  <div className="min-w-0">
                    <div className="font-mono font-medium">{mem.key}</div>
                    <div className="truncate" style={{ color: 'var(--muted)' }} title={mem.value}>{mem.value}</div>
                  </div>
                  <button
                    className="btn px-1.5 py-0.5 text-xs"
                    onClick={async () => {
                      await window.api.memoryDelete(mem.key)
                      void loadHub()
                    }}
                  >
                    <Trash2 size={11} />
                  </button>
                </div>
              ))}
              {memories.length === 0 && (
                <div className="text-xs" style={{ color: 'var(--muted)' }}>通过 /mcp 的 relay_memory_set 写入的记忆将显示在这里</div>
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between">
        <div className="text-sm" style={{ color: 'var(--muted)' }}>
          共 {servers.length} 个 MCP 服务 ·{' '}
          <span style={{ color: 'var(--ok)' }}>{servers.filter((s) => s.status === 'online').length} 在线</span> ·{' '}
          <span style={{ color: 'var(--bad)' }}>{servers.filter((s) => s.status === 'offline').length} 离线</span>
        </div>
        <button className="btn btn-primary" onClick={checkAll} disabled={checking}>
          {checking ? '检测中…' : '检测全部连接'}
        </button>
      </div>

      {[...groups.entries()].map(([agentId, list]) => {
        const agent = agentMap.get(agentId)
        return (
          <div key={agentId} className="card overflow-hidden">
            <div className="flex items-center gap-2 border-b px-4 py-3" style={{ borderColor: 'var(--border)' }}>
              <span className="h-2.5 w-2.5 rounded-full" style={{ background: agent?.color || '#666' }} />
              <span className="font-medium">{agent?.name || agentId}</span>
              <span className="text-xs" style={{ color: 'var(--muted)' }}>{list.length} 个服务</span>
            </div>
            <div className="divide-y" style={{ borderColor: 'var(--border)' }}>
              {list.map((s) => {
                const meta = STATUS_META[s.status]
                const Icon = meta.icon
                const open = expanded.has(s.id)
                return (
                  <div key={s.id}>
                    <div className="row-hover flex cursor-pointer items-center gap-3 px-4 py-3" onClick={() => toggle(s.id)}>
                      {open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
                      <span className="badge" style={{ background: meta.bg, color: meta.color }}>
                        <Icon size={12} /> {meta.label}
                      </span>
                      <span className="font-medium">{s.name}</span>
                      <span className="badge" style={{ background: '#6366f122', color: '#a5b4fc' }}>
                        {s.transport}
                      </span>
                      <span className="truncate font-mono text-xs" style={{ color: 'var(--muted)' }}>
                        {s.endpoint || '—'}
                      </span>
                      <span className="ml-auto shrink-0 text-xs" style={{ color: 'var(--muted)' }}>
                        {s.tools.length > 0 && `${s.tools.length} 个工具 · `}
                        {s.lastChecked ? `检测于 ${relativeTime(s.lastChecked)}` : '未检测'}
                      </span>
                    </div>
                    {open && (
                      <div className="px-10 pb-4">
                        {s.statusDetail && (
                          <div className="mb-2 text-xs" style={{ color: 'var(--muted)' }}>
                            状态详情：{s.statusDetail}
                          </div>
                        )}
                        {s.tools.length > 0 ? (
                          <div className="grid grid-cols-[repeat(auto-fill,minmax(280px,1fr))] gap-2">
                            {s.tools.map((t) => (
                              <div key={t.name} className="rounded-lg px-3 py-2 text-xs" style={{ background: 'var(--panel-2)' }}>
                                <div className="flex items-center gap-1.5 font-medium">
                                  <Wrench size={11} /> {t.name}
                                </div>
                                {t.description && (
                                  <div className="mt-1 line-clamp-2" style={{ color: 'var(--muted)' }}>{t.description}</div>
                                )}
                              </div>
                            ))}
                          </div>
                        ) : (
                          <div className="text-xs" style={{ color: 'var(--muted)' }}>
                            {s.transport === 'http' || s.transport === 'sse'
                              ? '连接成功后可加载工具列表；点击"检测全部连接"尝试拉取。'
                              : 'stdio 服务无法远程枚举工具，请查看智能体内配置。'}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          </div>
        )
      })}

      {servers.length === 0 && (
        <div className="card p-10 text-center" style={{ color: 'var(--muted)' }}>
          <Wrench size={28} className="mx-auto mb-3 opacity-50" />
          未发现 MCP 配置，或尚未扫描
        </div>
      )}
    </div>
  )
}
