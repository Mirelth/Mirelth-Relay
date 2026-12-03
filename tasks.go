package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 任务执行层（对应 src/main/execution-engine.ts）：
// 任务/子任务数据模型、依赖校验、就绪判定、队列，以及「拆解 / 执行」两个真正调 LLM 的动作。
// Electron 侧把执行器注入自它的 llmgw；Go 侧直接调本进程的网关（127.0.0.1:port）。

type SubTask struct {
	ID            string `json:"id"`
	Description   string `json:"description"`
	AssignedAgent string `json:"assignedAgent"`
	Status        string `json:"status"`
	Input         string `json:"input,omitempty"`
	Output        string `json:"output,omitempty"`
	StartedAt     int64  `json:"startedAt,omitempty"`
	CompletedAt   int64  `json:"completedAt,omitempty"`
	Error         string `json:"error,omitempty"`
}

type Task struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	Status         string    `json:"status"`
	Mode           string    `json:"mode"`
	SubTasks       []SubTask `json:"subTasks"`
	AssignedAgents []string  `json:"assignedAgents"`
	Dependencies   []string  `json:"dependencies"`
	CreatedAt      int64     `json:"createdAt"`
	CompletedAt    int64     `json:"completedAt,omitempty"`
	Output         string    `json:"output,omitempty"`
}

var tasksMu sync.Mutex

func tasksPath() string { return filepath.Join(configDir(), "tasks.json") }
func queuePath() string { return filepath.Join(configDir(), "queue.json") }

func getTasks() []Task {
	tasksMu.Lock()
	defer tasksMu.Unlock()
	return getTasksUnlocked()
}

func getTasksUnlocked() []Task {
	tasks := readJSONList[Task](tasksPath())
	for i := range tasks {
		if tasks[i].SubTasks == nil {
			tasks[i].SubTasks = []SubTask{}
		}
		if tasks[i].AssignedAgents == nil {
			tasks[i].AssignedAgents = []string{}
		}
		if tasks[i].Dependencies == nil {
			tasks[i].Dependencies = []string{}
		}
	}
	return tasks
}

func saveTasks(tasks []Task) error {
	tasksMu.Lock()
	defer tasksMu.Unlock()
	return writeJSONList(tasksPath(), tasks)
}

func (a *App) ListTasks() string { return toJSON(getTasks()) }

func (a *App) GetTask(id string) string {
	for _, t := range getTasks() {
		if t.ID == id {
			return toJSON(t)
		}
	}
	return "null"
}

// CreateTask 建任务；mode 缺省按 sequential。
func (a *App) CreateTask(raw string) string {
	var incoming struct {
		Title          string   `json:"title"`
		Description    string   `json:"description"`
		Mode           string   `json:"mode"`
		AssignedAgents []string `json:"assignedAgents"`
		Dependencies   []string `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(raw), &incoming); err != nil {
		return toJSON(map[string]any{"error": err.Error()})
	}
	if strings.TrimSpace(incoming.Title) == "" {
		return toJSON(map[string]any{"error": "任务标题不能为空"})
	}
	mode := incoming.Mode
	if mode == "" {
		mode = "sequential"
	}
	task := Task{
		ID:    fmt.Sprintf("task-%d-%s", time.Now().UnixMilli(), randomSuffix()),
		Title: incoming.Title, Description: incoming.Description, Status: "pending", Mode: mode,
		SubTasks: []SubTask{}, AssignedAgents: incoming.AssignedAgents,
		Dependencies: incoming.Dependencies, CreatedAt: time.Now().UnixMilli(),
	}
	if task.AssignedAgents == nil {
		task.AssignedAgents = []string{}
	}
	if task.Dependencies == nil {
		task.Dependencies = []string{}
	}
	tasks := getTasks()
	tasks = append(tasks, task)
	if err := saveTasks(tasks); err != nil {
		return toJSON(map[string]any{"error": err.Error()})
	}
	return toJSON(task)
}

func (a *App) UpdateTaskStatus(id, status string) string {
	tasks := getTasks()
	for i := range tasks {
		if tasks[i].ID != id {
			continue
		}
		tasks[i].Status = status
		if status == "completed" {
			tasks[i].CompletedAt = time.Now().UnixMilli()
		}
		_ = saveTasks(tasks)
		return toJSON(tasks[i])
	}
	return "null"
}

func (a *App) AssignSubTask(taskID, subTaskID, agentID string) string {
	tasks := getTasks()
	for i := range tasks {
		if tasks[i].ID != taskID {
			continue
		}
		for j := range tasks[i].SubTasks {
			if tasks[i].SubTasks[j].ID != subTaskID {
				continue
			}
			tasks[i].SubTasks[j].AssignedAgent = agentID
			_ = saveTasks(tasks)
			return toJSON(true)
		}
	}
	return toJSON(false)
}

func (a *App) MonitorTask(id string) string { return a.GetTask(id) }

func (a *App) CancelTask(id string) string {
	appQueue.cancelActive(id)
	appQueue.remove(id)
	tasks := getTasks()
	for i := range tasks {
		if tasks[i].ID != id {
			continue
		}
		tasks[i].Status = "cancelled"
		for j := range tasks[i].SubTasks {
			if tasks[i].SubTasks[j].Status == "running" || tasks[i].SubTasks[j].Status == "pending" {
				tasks[i].SubTasks[j].Status = "failed"
				tasks[i].SubTasks[j].Error = "任务已取消"
			}
		}
		_ = saveTasks(tasks)
		return toJSON(true)
	}
	return toJSON(false)
}

// dependenciesMet 判断依赖任务是否都已完成。
func dependenciesMet(task Task, byID map[string]Task) bool {
	for _, dep := range task.Dependencies {
		if t, ok := byID[dep]; !ok || t.Status != "completed" {
			return false
		}
	}
	return true
}

func (a *App) ReadyTasks() string {
	tasks := getTasks()
	byID := map[string]Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	out := []Task{}
	for _, t := range tasks {
		if t.Status == "pending" && dependenciesMet(t, byID) {
			out = append(out, t)
		}
	}
	return toJSON(out)
}

// ---------- 队列（持久化 + 后台执行器） ----------

type queueEntry struct {
	TaskID   string `json:"taskId"`
	Priority int    `json:"priority"`
}

type persistedQueue struct {
	Entries []queueEntry `json:"entries"`
	Paused  bool         `json:"paused"`
}

type taskQueue struct {
	mu         sync.Mutex
	entries    []queueEntry
	paused     bool
	running    bool
	processing string
	cancelFn   context.CancelFunc
	stopCh     chan struct{}
	wakeCh     chan struct{}
	persist    bool
}

var appQueue = &taskQueue{}

func (q *taskQueue) saveLocked() {
	if !q.persist {
		return
	}
	_ = os.MkdirAll(configDir(), 0700)
	b, err := json.MarshalIndent(persistedQueue{Entries: q.entries, Paused: q.paused}, "", "  ")
	if err == nil {
		_ = os.WriteFile(queuePath(), append(b, '\n'), 0600)
	}
}

func (q *taskQueue) load() {
	q.mu.Lock()
	defer q.mu.Unlock()
	b, err := os.ReadFile(queuePath())
	if err != nil {
		return
	}
	var pq persistedQueue
	if json.Unmarshal(b, &pq) == nil {
		q.entries = pq.Entries
		q.paused = pq.Paused
	}
}

func (q *taskQueue) wake() {
	q.mu.Lock()
	ch := q.wakeCh
	q.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (q *taskQueue) cancelActive(taskID string) {
	q.mu.Lock()
	if q.processing == taskID && q.cancelFn != nil {
		q.cancelFn()
	}
	q.mu.Unlock()
}

func (q *taskQueue) remove(taskID string) {
	q.mu.Lock()
	kept := make([]queueEntry, 0, len(q.entries))
	for _, e := range q.entries {
		if e.TaskID != taskID {
			kept = append(kept, e)
		}
	}
	q.entries = kept
	q.saveLocked()
	q.mu.Unlock()
}

func (q *taskQueue) snapshot() (entries []queueEntry, paused bool, running bool, processing string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]queueEntry{}, q.entries...), q.paused, q.running, q.processing
}

func (a *App) QueueStatus() string {
	entries, paused, running, processing := appQueue.snapshot()
	queue := make([]string, 0, len(entries))
	for _, e := range entries {
		queue = append(queue, e.TaskID)
	}
	var proc any
	if processing != "" {
		proc = processing
	}
	return toJSON(map[string]any{
		"running": running, "paused": paused, "pending": len(entries),
		"processing": proc, "queue": queue,
	})
}

func (a *App) QueueEnqueue(taskID string, priority int) string {
	appQueue.mu.Lock()
	found := false
	for i, e := range appQueue.entries {
		if e.TaskID == taskID {
			appQueue.entries[i].Priority = priority
			found = true
			break
		}
	}
	if !found {
		appQueue.entries = append(appQueue.entries, queueEntry{TaskID: taskID, Priority: priority})
	}
	// 优先级大的排前面，同优先级保持入队顺序
	for i := len(appQueue.entries) - 1; i > 0; i-- {
		if appQueue.entries[i-1].Priority < appQueue.entries[i].Priority {
			appQueue.entries[i-1], appQueue.entries[i] = appQueue.entries[i], appQueue.entries[i-1]
			continue
		}
		break
	}
	appQueue.saveLocked()
	appQueue.mu.Unlock()
	appQueue.wake()
	return toJSON(true)
}

func (a *App) QueuePause() string {
	appQueue.mu.Lock()
	appQueue.paused = true
	appQueue.saveLocked()
	appQueue.mu.Unlock()
	return toJSON(true)
}

func (a *App) QueueResume() string {
	appQueue.mu.Lock()
	appQueue.paused = false
	appQueue.saveLocked()
	appQueue.mu.Unlock()
	appQueue.wake()
	return toJSON(true)
}

func (a *App) QueueClear() string {
	appQueue.mu.Lock()
	appQueue.entries = nil
	appQueue.saveLocked()
	appQueue.mu.Unlock()
	return toJSON(true)
}

func (a *App) QueueTaskIDs() string {
	entries, _, _, _ := appQueue.snapshot()
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.TaskID)
	}
	return toJSON(out)
}

func (a *App) startQueueWorker() {
	appQueue.mu.Lock()
	if appQueue.running {
		appQueue.mu.Unlock()
		return
	}
	appQueue.persist = true
	appQueue.running = true
	stopCh := make(chan struct{})
	wakeCh := make(chan struct{}, 4)
	appQueue.stopCh = stopCh
	appQueue.wakeCh = wakeCh
	appQueue.mu.Unlock()

	appQueue.load()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			a.processNextQueuedTask(stopCh)
			select {
			case <-stopCh:
				return
			case <-wakeCh:
			case <-ticker.C:
			}
		}
	}()
}

func (a *App) stopQueueWorker() {
	appQueue.mu.Lock()
	if !appQueue.running {
		appQueue.mu.Unlock()
		return
	}
	appQueue.running = false
	if appQueue.cancelFn != nil {
		appQueue.cancelFn()
	}
	if appQueue.stopCh != nil {
		close(appQueue.stopCh)
		appQueue.stopCh = nil
	}
	appQueue.wakeCh = nil
	appQueue.mu.Unlock()
}

func (a *App) processNextQueuedTask(stopCh <-chan struct{}) {
	select {
	case <-stopCh:
		return
	default:
	}
	appQueue.mu.Lock()
	if appQueue.paused || len(appQueue.entries) == 0 || appQueue.processing != "" {
		appQueue.mu.Unlock()
		return
	}
	tasks := getTasks()
	byID := map[string]Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	pickedIdx := -1
	for i, e := range appQueue.entries {
		t, ok := byID[e.TaskID]
		if !ok || t.Status == "completed" || t.Status == "cancelled" {
			// 已无效的任务直接出队
			appQueue.entries = append(appQueue.entries[:i], appQueue.entries[i+1:]...)
			appQueue.saveLocked()
			appQueue.mu.Unlock()
			return
		}
		if dependenciesMet(t, byID) {
			pickedIdx = i
			break
		}
	}
	if pickedIdx < 0 {
		appQueue.mu.Unlock()
		return
	}
	taskID := appQueue.entries[pickedIdx].TaskID
	appQueue.entries = append(appQueue.entries[:pickedIdx], appQueue.entries[pickedIdx+1:]...)
	ctx, cancel := context.WithCancel(context.Background())
	appQueue.processing = taskID
	appQueue.cancelFn = cancel
	appQueue.saveLocked()
	appQueue.mu.Unlock()

	defer func() {
		cancel()
		appQueue.mu.Lock()
		appQueue.processing = ""
		appQueue.cancelFn = nil
		appQueue.mu.Unlock()
	}()

	a.runQueuedTask(ctx, taskID)
}

func (a *App) runQueuedTask(ctx context.Context, taskID string) {
	tasks := getTasks()
	var task *Task
	for i := range tasks {
		if tasks[i].ID == taskID {
			task = &tasks[i]
			break
		}
	}
	if task == nil {
		return
	}
	task.Status = "running"
	_ = saveTasks(tasks)

	if len(task.SubTasks) == 0 {
		if _, err := a.decomposeTask(taskID); err != nil {
			tasks = getTasks()
			for i := range tasks {
				if tasks[i].ID == taskID {
					tasks[i].Status = "failed"
					tasks[i].Output = err.Error()
					break
				}
			}
			_ = saveTasks(tasks)
			return
		}
	}

	tasks = getTasks()
	var current Task
	for _, t := range tasks {
		if t.ID == taskID {
			current = t
			break
		}
	}

	if current.Mode == "parallel" {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 3)
		for _, st := range current.SubTasks {
			if st.Status == "completed" {
				continue
			}
			subID := st.ID
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				a.executeSubTaskCtx(ctx, taskID, subID)
			}()
		}
		wg.Wait()
	} else {
		for _, st := range current.SubTasks {
			if ctx.Err() != nil {
				break
			}
			if st.Status == "completed" {
				continue
			}
			a.executeSubTaskCtx(ctx, taskID, st.ID)
		}
	}

	// 汇总任务最终状态
	tasks = getTasks()
	for i := range tasks {
		if tasks[i].ID != taskID {
			continue
		}
		if tasks[i].Status == "cancelled" {
			break
		}
		allDone, anyFailed := true, false
		var outs []string
		for _, st := range tasks[i].SubTasks {
			if st.Status != "completed" {
				allDone = false
			}
			if st.Status == "failed" {
				anyFailed = true
			}
			if st.Output != "" {
				outs = append(outs, st.Output)
			}
		}
		if allDone && len(tasks[i].SubTasks) > 0 {
			tasks[i].Status = "completed"
			tasks[i].CompletedAt = time.Now().UnixMilli()
		} else if anyFailed {
			tasks[i].Status = "failed"
		}
		if len(outs) > 0 {
			tasks[i].Output = strings.Join(outs, "\n---\n")
		}
		_ = saveTasks(tasks)
		break
	}
}

// ---------- 执行器：真调本进程网关 ----------

// gatewayModel 选一个当前可用的模型：优先显式指定的，其次任一启用账号声明的第一个模型。
func (a *App) gatewayModel(preferred string) string {
	if preferred != "" {
		return preferred
	}
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()
	if cfg == nil {
		return ""
	}
	for i := range cfg.Upstreams {
		if !cfg.Upstreams[i].Enabled {
			continue
		}
		if names := cfg.Upstreams[i].servedModels(); len(names) > 0 {
			return names[0]
		}
	}
	return ""
}

// callGateway 用本机网关做一次非流式补全；网关未启用或没上游时返回可读错误。
func (a *App) callGateway(model, prompt string) (string, error) {
	return a.callGatewayCtx(context.Background(), model, prompt)
}

func (a *App) callGatewayCtx(ctx context.Context, model, prompt string) (string, error) {
	if model == "" {
		return "", fmt.Errorf("尚未配置可用模型：请先在「网关」页添加上游账号")
	}
	if gatewayAddr(a.gw) == "" {
		return "", fmt.Errorf("网关未运行：请先在「网关」页启动")
	}
	a.mu.Lock()
	apiKey := ""
	if a.cfg != nil {
		apiKey = a.cfg.APIKey
	}
	a.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{
		"model": model,
		"messages": []any{
			map[string]any{"role": "system", "content": "你是任务执行助手，输出简洁、可直接使用的结果。"},
			map[string]any{"role": "user", "content": prompt},
		},
		"max_tokens": 2048,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gatewayAddr(a.gw)+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("网关返回 HTTP %d：%s", resp.StatusCode, truncate(string(body), 300))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("无法解析网关响应")
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("网关没有返回内容")
	}
	return parsed.Choices[0].Message.Content, nil
}

// decomposeTask 让模型把任务拆成 3-6 个子任务（要求 JSON 数组，解析失败时按行回退）。
func (a *App) decomposeTask(taskID string) ([]SubTask, error) {
	tasks := getTasks()
	var task *Task
	for i := range tasks {
		if tasks[i].ID == taskID {
			task = &tasks[i]
			break
		}
	}
	if task == nil {
		return nil, fmt.Errorf("任务不存在")
	}
	prompt := fmt.Sprintf(
		"把下面这个开发任务拆成 3-6 个可独立执行的子任务，每行一个，只输出 JSON 数组：[\"子任务1\",\"子任务2\"]\n\n任务：%s\n说明：%s",
		task.Title, task.Description)
	out, err := a.callGateway(a.gatewayModel(""), prompt)
	if err != nil {
		return nil, err
	}

	descriptions := []string{}
	if parsed := parseStringArray(out); len(parsed) > 0 {
		descriptions = parsed
	} else {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(strings.TrimLeft(line, "-*0123456789. "))
			if line != "" {
				descriptions = append(descriptions, line)
			}
		}
	}
	if len(descriptions) == 0 {
		return nil, fmt.Errorf("模型没有给出可用的子任务")
	}

	subTasks := make([]SubTask, 0, len(descriptions))
	for i, desc := range descriptions {
		subTasks = append(subTasks, SubTask{
			ID:            fmt.Sprintf("sub-%d-%d", time.Now().UnixMilli(), i),
			Description:   desc,
			AssignedAgent: firstAgent(task.AssignedAgents),
			Status:        "pending",
		})
	}
	task.SubTasks = subTasks
	if err := saveTasks(tasks); err != nil {
		return nil, err
	}
	return subTasks, nil
}

func (a *App) DecomposeTask(taskID string) string {
	subTasks, err := a.decomposeTask(taskID)
	if err != nil {
		return toJSON(map[string]any{"error": err.Error()})
	}
	return toJSON(subTasks)
}

func parseStringArray(raw string) []string {
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return nil
	}
	var out []string
	if json.Unmarshal([]byte(raw[start:end+1]), &out) != nil {
		return nil
	}
	return out
}

func firstAgent(agents []string) string {
	if len(agents) > 0 {
		return agents[0]
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ExecuteSubTask：约束校验 → 调网关 → 信任度回写；失败记摩擦点。
func (a *App) ExecuteSubTask(taskID, subTaskID string) string {
	return a.executeSubTaskCtx(context.Background(), taskID, subTaskID)
}

func (a *App) executeSubTaskCtx(ctx context.Context, taskID, subTaskID string) string {
	tasksMu.Lock()
	tasks := getTasksUnlocked()
	ti, si := -1, -1
	for i := range tasks {
		if tasks[i].ID == taskID {
			ti = i
			for j := range tasks[i].SubTasks {
				if tasks[i].SubTasks[j].ID == subTaskID {
					si = j
					break
				}
			}
			break
		}
	}
	if ti < 0 {
		tasksMu.Unlock()
		return toJSON(map[string]any{"error": "任务不存在"})
	}
	if si < 0 {
		tasksMu.Unlock()
		return toJSON(map[string]any{"error": "子任务不存在"})
	}

	agent := tasks[ti].SubTasks[si].AssignedAgent
	desc := tasks[ti].SubTasks[si].Description
	model := a.gatewayModel(agent)
	var tokensToday int64
	var costToday float64
	if a.store != nil {
		tokensToday, costToday = a.store.TodayUsageSummary(model)
		if tokensToday == 0 && agent != "" {
			tokensToday, costToday = a.store.TodayUsageSummary(agent)
		}
	}
	cctx := ConstraintContext{
		Model:       model,
		TokensToday: tokensToday,
		CostToday:   costToday,
		CurrentHour: time.Now().Hour(),
		hasHour:     true,
	}
	warnings := []string{}
	for _, v := range validateConstraints(agent, cctx) {
		allowed, msg := handleViolation(v)
		if !allowed {
			tasks[ti].SubTasks[si].Status = "failed"
			tasks[ti].SubTasks[si].Error = msg
			_ = writeJSONList(tasksPath(), tasks)
			tasksMu.Unlock()
			return toJSON(map[string]any{"error": msg})
		}
		if msg != "" {
			warnings = append(warnings, msg)
		}
	}

	tasks[ti].SubTasks[si].Status = "running"
	tasks[ti].SubTasks[si].StartedAt = time.Now().UnixMilli()
	_ = writeJSONList(tasksPath(), tasks)
	tasksMu.Unlock()

	started := time.Now()
	output, err := a.callGatewayCtx(ctx, model, desc)

	tasksMu.Lock()
	tasks = getTasksUnlocked()
	ti, si = -1, -1
	for i := range tasks {
		if tasks[i].ID == taskID {
			ti = i
			for j := range tasks[i].SubTasks {
				if tasks[i].SubTasks[j].ID == subTaskID {
					si = j
					break
				}
			}
			break
		}
	}
	if ti < 0 || si < 0 {
		tasksMu.Unlock()
		return toJSON(map[string]any{"error": "任务或子任务已不存在"})
	}
	if err != nil {
		tasks[ti].SubTasks[si].Status = "failed"
		tasks[ti].SubTasks[si].Error = err.Error()
		tasks[ti].SubTasks[si].CompletedAt = time.Now().UnixMilli()
		_ = writeJSONList(tasksPath(), tasks)
		tasksMu.Unlock()
		updateTrustScore(agent, false, float64(time.Since(started).Milliseconds()))
		recordFrictionPoint(FrictionPoint{
			ID: "fp-" + randomSuffix(), AgentID: agent, TaskID: taskID,
			Description: err.Error(), Category: "error", CreatedAt: time.Now().UnixMilli(),
		})
		return toJSON(map[string]any{"error": err.Error()})
	}

	if len(warnings) > 0 {
		output = strings.Join(warnings, "；") + "\n" + output
	}
	tasks[ti].SubTasks[si].Status = "completed"
	tasks[ti].SubTasks[si].Output = output
	tasks[ti].SubTasks[si].CompletedAt = time.Now().UnixMilli()
	allDone := true
	for _, st := range tasks[ti].SubTasks {
		if st.Status != "completed" {
			allDone = false
			break
		}
	}
	if allDone {
		tasks[ti].Status = "completed"
		tasks[ti].CompletedAt = time.Now().UnixMilli()
	}
	_ = writeJSONList(tasksPath(), tasks)
	tasksMu.Unlock()
	updateTrustScore(agent, true, float64(time.Since(started).Milliseconds()))
	return toJSON(map[string]any{"output": output})
}
