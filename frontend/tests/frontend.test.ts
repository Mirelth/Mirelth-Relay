import test from 'node:test'
import assert from 'node:assert/strict'
import { toCsv } from '../src/shared/csv.ts'
import { formatTokens, formatBytes, formatMoneyCny, relativeTime } from '../src/lib/format.ts'
import { call, callRaw, fmtNum, fmtMoney } from '../src/relay.ts'
import { api } from '../src/api.ts'

test('toCsv escapes quotes, commas, and newlines per RFC 4180', () => {
  const csv = toCsv(['a', 'b'], [
    ['plain', 42],
    ['hello, "world"', 'line1\nline2']
  ])
  assert.equal(csv, 'a,b\r\nplain,42\r\n"hello, ""world""","line1\nline2"')
})

test('format utilities handle boundaries and units', () => {
  assert.equal(formatTokens(999), '999')
  assert.equal(formatTokens(1500), '1.5K')
  assert.equal(formatTokens(2_500_000), '2.50M')
  assert.equal(formatTokens(3_000_000_000), '3.00B')
  assert.equal(formatBytes(-1), '—')
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(2048), '2.0 KB')
  assert.equal(formatMoneyCny(0), '¥0')
  assert.equal(formatMoneyCny(0.015), '¥0.015')
  assert.equal(formatMoneyCny(12.345), '¥12.35')
  assert.equal(formatMoneyCny(15000), '¥1.50万')
  assert.equal(relativeTime(undefined), '—')
  assert.equal(fmtNum(12345), '1.23万')
  assert.equal(fmtMoney(1.5), '¥1.50')
})

test('relay call/callRaw uses Wails binding when available and falls back to /_relay/call', async () => {
  const prevWindow = (globalThis as any).window
  const prevFetch = globalThis.fetch
  try {
    ;(globalThis as any).window = {
      go: {
        main: {
          App: {
            GetGatewayStatus: async () => JSON.stringify({ running: true, addr: 'http://127.0.0.1:8790/v1' }),
            RevealKey: async () => 'atgw-raw-key'
          }
        }
      }
    }
    const status = await call<{ running: boolean }>('GetGatewayStatus')
    assert.deepEqual(status, { running: true, addr: 'http://127.0.0.1:8790/v1' })
    assert.equal(await callRaw('RevealKey'), 'atgw-raw-key')

    ;(globalThis as any).window = {}
    let calledUrl = ''
    let calledBody = ''
    globalThis.fetch = (async (input: any, init: any) => {
      calledUrl = String(input)
      calledBody = String(init?.body ?? '')
      return {
        ok: true,
        text: async () => JSON.stringify({ ok: true })
      } as any
    }) as typeof fetch

    const res = await call<{ ok: boolean }>('SaveConfig', '{"port":8790}')
    assert.equal(calledUrl, '/_relay/call/SaveConfig')
    assert.equal(calledBody, JSON.stringify({ args: ['{"port":8790}'] }))
    assert.deepEqual(res, { ok: true })
  } finally {
    ;(globalThis as any).window = prevWindow
    globalThis.fetch = prevFetch
  }
})

test('api.ts dispatches through Wails App.Invoke and /_relay/invoke fallback', async () => {
  const prevWindow = (globalThis as any).window
  const prevFetch = globalThis.fetch
  try {
    ;(globalThis as any).window = {
      go: {
        main: {
          App: {
            Invoke: async (ch: string, args: string) => JSON.stringify({ ch, args: JSON.parse(args) })
          }
        }
      }
    }
    const viaWails = await api.listMcp('claude-code')
    assert.deepEqual(viaWails, { ch: 'mcp:list', args: ['claude-code'] })

    ;(globalThis as any).window = {}
    let fetchedPayload: any = null
    globalThis.fetch = (async (_input: any, init: any) => {
      fetchedPayload = JSON.parse(String(init?.body))
      return { ok: true, text: async () => JSON.stringify({ ok: true }) } as any
    }) as typeof fetch
    const viaHttp = await api.gwGet()
    assert.deepEqual(fetchedPayload, { channel: 'gw:get', args: [] })
    assert.deepEqual(viaHttp, { ok: true })
  } finally {
    ;(globalThis as any).window = prevWindow
    globalThis.fetch = prevFetch
  }
})
