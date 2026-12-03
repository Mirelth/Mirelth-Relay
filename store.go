package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type UsageRow struct {
	RequestID    string  `json:"requestId"`
	TS           int64   `json:"ts"`
	Model        string  `json:"model"`
	Source       string  `json:"source"`
	AccountID    string  `json:"accountId,omitempty"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	CacheRead    int64   `json:"cacheRead"`
	CacheWrite   int64   `json:"cacheWrite"`
	Reasoning    int64   `json:"reasoning"`
	Requests     int64   `json:"requests"`
	CostUSD      float64 `json:"costUsd"`
	Estimated    bool    `json:"estimated"`
	Status       string  `json:"status"`
	LatencyMS    int64   `json:"latencyMs"`
}

type AccountDailyUsage struct {
	Tokens  int64   `json:"tokens"`
	CostUSD float64 `json:"costUsd"`
}

type ViolationRecord struct {
	ID        int64  `json:"id"`
	TS        int64  `json:"ts"`
	Agent     string `json:"agent"`
	Model     string `json:"model"`
	RuleID    string `json:"ruleId"`
	Type      string `json:"type"`
	Action    string `json:"action"`
	Message   string `json:"message"`
}

func (u UsageRow) Total() int64 {
	return u.InputTokens + u.OutputTokens + u.CacheRead + u.CacheWrite + u.Reasoning
}

type Store struct {
	db        *sql.DB
	mu        sync.Mutex
	lastPrune time.Time
}

func openStore() (*Store, error) {
	return openStoreAt(filepath.Join(configDir(), "relay.db"))
}

func openStoreAt(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`pragma journal_mode = WAL;
pragma busy_timeout = 5000;
pragma synchronous = NORMAL;
create table if not exists gw_usage (
  request_id text primary key,
  ts integer not null,
  model text,
  source text,
  input_tokens integer default 0,
  output_tokens integer default 0,
  cache_read integer default 0,
  cache_write integer default 0,
  reasoning integer default 0,
  requests integer default 1,
  cost_usd real default 0,
  estimated integer default 0,
  status text,
  latency_ms integer default 0
);
create index if not exists idx_gw_usage_ts on gw_usage(ts);
create index if not exists idx_gw_usage_model on gw_usage(model);
create table if not exists gw_request (
  id text primary key,
  ts integer not null,
  endpoint text,
  agent text,
  model text,
  status integer default 0,
  ms integer default 0,
  tries integer default 0,
  ttft_ms integer default 0,
  first_byte_ms integer default 0,
  flow_ms integer default 0,
  input_tokens integer default 0,
  output_tokens integer default 0,
  cache_read integer default 0,
  cache_write integer default 0,
  reasoning integer default 0,
  up_bytes integer default 0,
  error text
);
create index if not exists idx_gw_request_ts on gw_request(ts);
create table if not exists gw_attempt (
  req_id text not null,
  idx integer not null,
  ts integer not null,
  account text,
  model text,
  status integer default 0,
  ms integer default 0,
  ttft_ms integer default 0,
  err text,
  retry_after_ms integer default 0,
  cooldown_ms integer default 0,
  skipped integer default 0,
  primary key (req_id, idx)
);
create index if not exists idx_gw_attempt_ts on gw_attempt(ts);
create table if not exists gw_violation (
  id integer primary key autoincrement,
  ts integer not null,
  agent text,
  model text,
  rule_id text,
  type text,
  action text,
  message text
);
create index if not exists idx_gw_violation_ts on gw_violation(ts);
create table if not exists relay_memory (
  key text primary key,
  value text not null,
  tags text default '',
  updated_at integer not null
);`); err != nil {
		db.Close()
		return nil, err
	}
	// 幂等列迁移，兼容已有 relay.db。
	for _, stmt := range []string{
		`alter table gw_usage add column account_id text default ''`,
		`alter table gw_request add column protocol text default ''`,
		`alter table gw_request add column route_group text default ''`,
		`alter table gw_request add column upstream_model text default ''`,
		`alter table gw_request add column affinity_hit integer default 0`,
		`alter table gw_request add column privacy_masks integer default 0`,
		`alter table gw_request add column constraint_note text default ''`,
	} {
		_, _ = db.Exec(stmt)
	}
	if err := createScanSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Insert(u UsageRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`insert or ignore into gw_usage
(request_id, ts, model, source, account_id, input_tokens, output_tokens, cache_read, cache_write, reasoning, requests, cost_usd, estimated, status, latency_ms)
values (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.RequestID, u.TS, u.Model, u.Source, u.AccountID, u.InputTokens, u.OutputTokens,
		u.CacheRead, u.CacheWrite, u.Reasoning, u.Requests, u.CostUSD,
		boolInt(u.Estimated), u.Status, u.LatencyMS)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) Recent(limit int) ([]UsageRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.query(`select request_id, ts, model, source, input_tokens, output_tokens,
cache_read, cache_write, reasoning, requests, cost_usd, estimated, status, latency_ms
from gw_usage order by ts desc limit ?`, limit)
}

func (s *Store) RowsSince(since int64) ([]UsageRow, error) {
	return s.query(`select request_id, ts, model, source, input_tokens, output_tokens,
cache_read, cache_write, reasoning, requests, cost_usd, estimated, status, latency_ms
from gw_usage where ts >= ? order by ts desc`, since)
}

func (s *Store) query(sqlText string, args ...any) ([]UsageRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageRow{}
	for rows.Next() {
		var u UsageRow
		var est int
		if err := rows.Scan(&u.RequestID, &u.TS, &u.Model, &u.Source, &u.InputTokens,
			&u.OutputTokens, &u.CacheRead, &u.CacheWrite, &u.Reasoning, &u.Requests,
			&u.CostUSD, &est, &u.Status, &u.LatencyMS); err != nil {
			return nil, err
		}
		u.Estimated = est == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }

// ---------- 请求轨迹 ----------

// InsertTrace 写入一条请求轨迹与它的全部尝试（同一事务，避免只写了半边）。
func (s *Store) InsertTrace(t TraceRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`insert or replace into gw_request
(id, ts, endpoint, agent, model, protocol, route_group, upstream_model, affinity_hit, privacy_masks, constraint_note,
 status, ms, tries, ttft_ms, first_byte_ms, flow_ms,
 input_tokens, output_tokens, cache_read, cache_write, reasoning, up_bytes, error)
values (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.TS, t.Endpoint, t.Agent, t.Model, t.Protocol, t.Group, t.UpstreamModel,
		boolInt(t.AffinityHit), t.PrivacyMasks, t.ConstraintNote,
		t.Status, t.MS, t.Tries, t.TTFTMS, t.FirstByteMS, t.FlowMS,
		t.InputTokens, t.OutputTokens, t.CacheRead, t.CacheWrite,
		t.Reasoning, t.UpBytes, t.Error); err != nil {
		return err
	}
	for _, a := range t.Attempts {
		if _, err := tx.Exec(`insert or replace into gw_attempt
(req_id, idx, ts, account, model, status, ms, ttft_ms, err, retry_after_ms, cooldown_ms, skipped)
values (?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.ID, a.Index, t.TS, a.Account, a.Model, a.Status, a.MS, a.TTFTMS,
			a.Error, a.RetryAfterMS, a.CooldownMS, boolInt(a.Skipped)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 最多每 30 分钟裁一次，保留近 7 天。
	if time.Since(s.lastPrune) > 30*time.Minute {
		s.lastPrune = time.Now()
		_ = s.pruneLocked(time.Now().Add(-traceRetention).UnixMilli())
	}
	return nil
}

// RecentTraces 返回最近的请求轨迹（含各自尝试），供观测页直接渲染。
func (s *Store) RecentTraces(limit int) ([]TraceRequest, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`select id, ts, endpoint, agent, model,
coalesce(protocol,''), coalesce(route_group,''), coalesce(upstream_model,''),
coalesce(affinity_hit,0), coalesce(privacy_masks,0), coalesce(constraint_note,''),
status, ms, tries, ttft_ms, first_byte_ms, flow_ms, input_tokens, output_tokens, cache_read, cache_write, reasoning, up_bytes, error
from gw_request order by ts desc limit ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TraceRequest{}
	for rows.Next() {
		var t TraceRequest
		var aff int
		if err := rows.Scan(&t.ID, &t.TS, &t.Endpoint, &t.Agent, &t.Model,
			&t.Protocol, &t.Group, &t.UpstreamModel, &aff, &t.PrivacyMasks, &t.ConstraintNote,
			&t.Status, &t.MS, &t.Tries, &t.TTFTMS, &t.FirstByteMS, &t.FlowMS,
			&t.InputTokens, &t.OutputTokens, &t.CacheRead, &t.CacheWrite, &t.Reasoning, &t.UpBytes, &t.Error); err != nil {
			return nil, err
		}
		t.AffinityHit = aff == 1
		t.Attempts = []Attempt{}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	byID := make(map[string]*TraceRequest, len(out))
	ids := make([]any, 0, len(out))
	for i := range out {
		byID[out[i].ID] = &out[i]
		ids = append(ids, out[i].ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	q := `select req_id, idx, account, model, status, ms, ttft_ms, err, retry_after_ms, cooldown_ms, skipped
from gw_attempt where req_id in (?` + strings.Repeat(",?", len(ids)-1) + `) order by req_id, idx`
	arows, err := s.db.Query(q, ids...)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var (
			reqID string
			a     Attempt
			skip  int
		)
		if err := arows.Scan(&reqID, &a.Index, &a.Account, &a.Model, &a.Status, &a.MS, &a.TTFTMS,
			&a.Error, &a.RetryAfterMS, &a.CooldownMS, &skip); err != nil {
			return nil, err
		}
		a.Skipped = skip == 1
		if t := byID[reqID]; t != nil {
			t.Attempts = append(t.Attempts, a)
		}
	}
	return out, arows.Err()
}

// TraceStats 汇总一个时间窗口内的观测指标。
func (s *Store) TraceStats(since int64) (TraceStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRow(`select count(*),
coalesce(sum(case when status = 0 or status >= 400 then 1 else 0 end), 0),
coalesce(sum(case when tries > 1 then 1 else 0 end), 0),
coalesce(avg(case when ttft_ms > 0 then ttft_ms end), 0),
coalesce(avg(ms), 0)
from gw_request where ts >= ?`, since)
	var st TraceStats
	if err := row.Scan(&st.Requests, &st.Failures, &st.Retried, &st.AvgTTFTMS, &st.AvgMS); err != nil {
		return st, err
	}
	return st, nil
}

// AccountAttemptStat 是账号面板上的一小时成败计数。
func (s *Store) AccountAttemptStats(since int64) (map[string]AccountAttemptStat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`select account,
coalesce(sum(case when status >= 200 and status < 300 then 1 else 0 end), 0),
coalesce(sum(case when status = 0 or status >= 400 then 1 else 0 end), 0)
from gw_attempt where ts >= ? and skipped = 0 and account != '' group by account`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AccountAttemptStat{}
	for rows.Next() {
		var (
			id string
			st AccountAttemptStat
		)
		if err := rows.Scan(&id, &st.OK, &st.Fail); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// PruneTraces 删除早于 before 的轨迹，避免库无限增长。
func (s *Store) PruneTraces(before int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked(before)
}

func (s *Store) pruneLocked(before int64) error {
	if _, err := s.db.Exec(`delete from gw_attempt where ts < ?`, before); err != nil {
		return err
	}
	_, err := s.db.Exec(`delete from gw_request where ts < ?`, before)
	return err
}

// TodayUsageSummary 返回今日匹配模型或调用方的 token 总量与成本（USD）。
// key 为空或 "*" 时统计今日全部网关请求。
func (s *Store) TodayUsageSummary(key string) (int64, float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	today := startOfDay().UnixMilli()
	var row *sql.Row
	if key == "" || key == "*" {
		row = s.db.QueryRow(`select coalesce(sum(input_tokens+output_tokens+cache_read+cache_write+reasoning),0),
coalesce(sum(cost_usd),0) from gw_usage where ts >= ?`, today)
	} else {
		row = s.db.QueryRow(`select coalesce(sum(input_tokens+output_tokens+cache_read+cache_write+reasoning),0),
coalesce(sum(cost_usd),0) from gw_usage where ts >= ? and (model = ? or source = ?)`, today, key, key)
	}
	var tokens int64
	var cost float64
	_ = row.Scan(&tokens, &cost)
	return tokens, cost
}

// TodayUsageByAccount 按账号聚合今日用量与成本（供额度感知路由使用）。
func (s *Store) TodayUsageByAccount() map[string]AccountDailyUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]AccountDailyUsage{}
	today := startOfDay().UnixMilli()
	rows, err := s.db.Query(`select account_id,
coalesce(sum(input_tokens+output_tokens+cache_read+cache_write+reasoning),0),
coalesce(sum(cost_usd),0) from gw_usage where ts >= ? and account_id != '' group by account_id`, today)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var u AccountDailyUsage
		if rows.Scan(&id, &u.Tokens, &u.CostUSD) == nil {
			out[id] = u
		}
	}
	return out
}

func (s *Store) InsertViolation(v ViolationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`insert into gw_violation (ts, agent, model, rule_id, type, action, message) values (?,?,?,?,?,?,?)`,
		v.TS, v.Agent, v.Model, v.RuleID, v.Type, v.Action, v.Message)
	return err
}

func (s *Store) RecentViolations(limit int) ([]ViolationRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`select id, ts, agent, model, rule_id, type, action, message
from gw_violation order by ts desc, id desc limit ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ViolationRecord{}
	for rows.Next() {
		var v ViolationRecord
		if err := rows.Scan(&v.ID, &v.TS, &v.Agent, &v.Model, &v.RuleID, &v.Type, &v.Action, &v.Message); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type MemoryEntry struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Tags      string `json:"tags,omitempty"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (s *Store) MemoryPut(key, value, tags string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`insert or replace into relay_memory (key, value, tags, updated_at) values (?,?,?,?)`,
		key, value, tags, time.Now().UnixMilli())
	return err
}

func (s *Store) MemoryGet(key string) (*MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.db.QueryRow(`select key, value, tags, updated_at from relay_memory where key = ?`, key)
	var m MemoryEntry
	if err := row.Scan(&m.Key, &m.Value, &m.Tags, &m.UpdatedAt); err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) MemoryList(prefix string) ([]MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		rows *sql.Rows
		err  error
	)
	if prefix != "" {
		rows, err = s.db.Query(`select key, value, tags, updated_at from relay_memory where key like ? order by updated_at desc limit 200`, prefix+"%")
	} else {
		rows, err = s.db.Query(`select key, value, tags, updated_at from relay_memory order by updated_at desc limit 200`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryEntry{}
	for rows.Next() {
		var m MemoryEntry
		if err := rows.Scan(&m.Key, &m.Value, &m.Tags, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) MemoryDelete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`delete from relay_memory where key = ?`, key)
	return err
}
