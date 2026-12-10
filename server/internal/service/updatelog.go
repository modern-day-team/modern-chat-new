package service

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 更新任务持久化与日志窗口。
//
// 设计目标（用户需求）：
//   - 后台每次更新任务都有可回看的历史记录，进程重启后仍能看到「执行了什么」；
//   - 轮询响应只带「当前行往前共 N 行」的窗口，绝不把全量日志推给前端；
//   - 更早内容由前端按 before 游标分页加载，且加载前先卸载已加载行。
//
// 存储布局（logDir 默认 DATA_DIR/logs）：
//   update-jobs.json        任务索引（最多 50 条，临时文件 + rename 原子写）
//   update-<jobid>.log      单个任务的完整日志（纯文本，一行一条）
//
// service 层不依赖 store / DB：索引与日志都落在数据目录文件里。

const (
	maxUpdateJobs   = 50  // 任务索引上限（超出后淘汰最旧任务及其日志文件）
	defaultLogLimit = 30  // 默认窗口行数
	maxLogLimit     = 100 // 单次窗口行数上限
	updateJobsFile  = "update-jobs.json"
)

// UpdateJob 一次更新任务的索引记录。序号 ID 单调递增。
type UpdateJob struct {
	ID         string `json:"id"`
	Trigger    string `json:"trigger"` // manual | auto
	Mode       string `json:"mode"`    // release | source
	StartedAt  string `json:"startedAt"`
	EndedAt    string `json:"endedAt,omitempty"`
	Result     string `json:"result"` // running | success | failed | restarting
	FromSHA    string `json:"fromSha,omitempty"`
	ToSHA      string `json:"toSha,omitempty"`
	LinesTotal int    `json:"linesTotal"`
	LogFile    string `json:"logFile"` // 文件名（相对 logDir），便于数据目录整体搬迁
}

// LogWindow 日志窗口。Start/End 为 0-based 行号区间（End 为开区间）。
type LogWindow struct {
	Start int      `json:"start"`
	End   int      `json:"end"`
	Total int      `json:"total"`
	More  bool     `json:"more"`
	Lines []string `json:"lines"`
}

// updateJobIndex 索引文件结构。
type updateJobIndex struct {
	Jobs []UpdateJob `json:"jobs"`
}

// updateJobStore 是 Updater 内嵌的任务存储字段集合的初始化辅助（避免在
// updater.go 的结构体定义里塞过多注释）。
//
// Updater 结构体新增字段：
//   logDir  string
//   jobsMu  sync.Mutex
//   jobs    []UpdateJob
//   jobID   string
//
// 这里只提供方法。

// SetLogDir 设置持久化目录并加载既有任务索引。main 在装配 Updater 后调用。
func (u *Updater) SetLogDir(dir string) {
	u.jobsMu.Lock()
	u.logDir = strings.TrimSpace(dir)
	u.jobsMu.Unlock()
	u.loadJobs()
}

// effectiveLogDir 返回日志目录；未显式设置时回退 DATA_DIR/logs。
func (u *Updater) effectiveLogDir() string {
	if d := strings.TrimSpace(u.logDir); d != "" {
		return d
	}
	if d := strings.TrimSpace(os.Getenv("DATA_DIR")); d != "" {
		return filepath.Join(d, "logs")
	}
	return ""
}

// Busy 是否有更新任务正在进行中（供 SourceWatcher 判定）。
func (u *Updater) Busy() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.busy
}

// loadJobs 读取索引文件；损坏 / 缺失时按空索引处理（不阻塞服务启动）。
func (u *Updater) loadJobs() {
	dir := u.effectiveLogDir()
	if dir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, updateJobsFile))
	if err != nil {
		return
	}
	var idx updateJobIndex
	if json.Unmarshal(data, &idx) != nil {
		return
	}
	jobs := make([]UpdateJob, 0, len(idx.Jobs))
	for _, j := range idx.Jobs {
		if strings.TrimSpace(j.ID) == "" {
			continue
		}
		if j.LogFile == "" {
			j.LogFile = "update-" + j.ID + ".log"
		}
		jobs = append(jobs, j)
	}
	settled := false
	for i := range jobs {
		if jobs[i].Result == "restarting" {
			// 进程自重启后服务已重新拉起并加载了索引，说明重启已完成；
			// 否则该任务会永远停在「重启中」。
			jobs[i].Result = "success"
			settled = true
		}
	}
	if len(jobs) > maxUpdateJobs {
		jobs = jobs[len(jobs)-maxUpdateJobs:]
	}
	u.jobsMu.Lock()
	u.jobs = jobs
	if settled {
		// 把结算结果写回索引，避免下次启动重复处理。
		u.persistJobsLocked()
	}
	u.jobsMu.Unlock()
}

// nextJobIDLocked 生成单调递增的任务 ID。调用方需持有 jobsMu。
func (u *Updater) nextJobIDLocked() string {
	max := 0
	for _, j := range u.jobs {
		if n, err := strconv.Atoi(j.ID); err == nil && n > max {
			max = n
		}
	}
	return strconv.Itoa(max + 1)
}

// beginJob 记录一次任务开始。返回后 run 期间的日志都写入该任务文件。
func (u *Updater) beginJob(trigger, mode string) {
	dir := u.effectiveLogDir()
	if dir == "" {
		return
	}
	if trigger != "auto" {
		trigger = "manual"
	}
	from := ""
	if mode == "source" {
		// 源码更新改为一次性工作区后安装目录不再 git pull，其 HEAD 会长期停在
		// 旧位置；基线必须优先取「已构建 commit」记录，否则任务列表每次都会
		// 显示同一个过期编号。
		if sha := strings.TrimSpace(u.BuiltSHA()); sha != "" {
			from = sha
		} else {
			from, _ = u.gitOutput(u.rootDir, "rev-parse", "HEAD")
			from = strings.TrimSpace(from)
		}
	}
	u.jobsMu.Lock()
	defer u.jobsMu.Unlock()
	id := u.nextJobIDLocked()
	job := UpdateJob{
		ID:        id,
		Trigger:   trigger,
		Mode:      mode,
		StartedAt: rfc3339(time.Now()),
		Result:    "running",
		FromSHA:   from,
		LogFile:   "update-" + id + ".log",
	}
	u.jobs = append(u.jobs, job)
	var pruned []UpdateJob
	if len(u.jobs) > maxUpdateJobs {
		pruned = u.jobs[:len(u.jobs)-maxUpdateJobs]
		u.jobs = u.jobs[len(u.jobs)-maxUpdateJobs:]
	}
	u.jobID = id

	// 日志文件先创建（截断），保证轮询立刻可读。
	full := filepath.Join(dir, job.LogFile)
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(full, nil, 0o644)

	u.persistJobsLocked()
	for _, p := range pruned {
		_ = os.Remove(filepath.Join(dir, p.LogFile))
	}
}

// setJobTarget 记录本次源码更新任务的目标 commit，供任务结束时写入 toSha。
// 一次性工作区方案下安装目录 HEAD 不再前进，任务历史必须显式记录目标版本，
// 否则列表里会一直显示同一个过期编号。
func (u *Updater) setJobTarget(sha string) {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return
	}
	u.jobsMu.Lock()
	defer u.jobsMu.Unlock()
	if u.jobID == "" {
		return
	}
	for i := range u.jobs {
		if u.jobs[i].ID == u.jobID {
			u.jobs[i].ToSHA = sha
			break
		}
	}
	u.persistJobsLocked()
}

// finishJob 在任务结束时落定结果。phase 来自 Updater（先读取再拿 jobsMu，
// 保持与 log() 一致的加锁顺序 u.mu → jobsMu）。
func (u *Updater) finishJob() {
	u.mu.Lock()
	phase := u.phase
	u.mu.Unlock()

	u.jobsMu.Lock()
	defer u.jobsMu.Unlock()
	if u.jobID == "" {
		return
	}
	for i := range u.jobs {
		if u.jobs[i].ID != u.jobID {
			continue
		}
		u.jobs[i].EndedAt = rfc3339(time.Now())
		switch phase {
		case "failed":
			u.jobs[i].Result = "failed"
		case "restarting":
			u.jobs[i].Result = "restarting"
		default:
			u.jobs[i].Result = "success"
		}
		if u.jobs[i].Mode == "source" && u.jobs[i].ToSHA == "" {
			// 优先用本次任务实际构建的 commit（setJobTarget 记录，或构建记录文件）；
			// 安装目录 HEAD 在一次性工作区方案下不再前进，只能作最后兜底。
			if sha := strings.TrimSpace(u.BuiltSHA()); sha != "" {
				u.jobs[i].ToSHA = sha
			} else {
				to, _ := u.gitOutput(u.rootDir, "rev-parse", "HEAD")
				u.jobs[i].ToSHA = strings.TrimSpace(to)
			}
		}
		break
	}
	u.persistJobsLocked()
}

// persistJobsLocked 原子写索引（临时文件 + rename）。调用方需持有 jobsMu。
func (u *Updater) persistJobsLocked() {
	dir := u.effectiveLogDir()
	if dir == "" {
		return
	}
	data, err := json.Marshal(updateJobIndex{Jobs: u.jobs})
	if err != nil {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	tmp, err := os.CreateTemp(dir, ".update-jobs-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, filepath.Join(dir, updateJobsFile)); err != nil {
		_ = os.Remove(tmpName)
	}
}

// appendJobLine 把一行日志追加到当前任务文件。log() 在释放 u.mu 后调用，
// 避免文件 IO 阻塞状态快照。
func (u *Updater) appendJobLine(line string) {
	u.jobsMu.Lock()
	defer u.jobsMu.Unlock()
	if u.jobID == "" {
		return
	}
	dir := u.effectiveLogDir()
	if dir == "" {
		return
	}
	for i := range u.jobs {
		if u.jobs[i].ID != u.jobID {
			continue
		}
		path := filepath.Join(dir, u.jobs[i].LogFile)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		_, err = f.WriteString(line + "\n")
		_ = f.Close()
		if err == nil {
			u.jobs[i].LinesTotal++
		}
		return
	}
}

// Jobs 返回最近的任务索引（新的在前）。limit 默认 20，上限 50。
func (u *Updater) Jobs(limit int) []UpdateJob {
	if u == nil {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > maxUpdateJobs {
		limit = maxUpdateJobs
	}
	u.jobsMu.Lock()
	dir := u.effectiveLogDir()
	out := make([]UpdateJob, 0, maxUpdateJobs)
	for i := len(u.jobs) - 1; i >= 0 && len(out) < limit; i-- {
		j := u.jobs[i]
		// 进程异常退出时 LinesTotal 可能未落盘，按文件真实行数补齐。
		if j.LinesTotal == 0 && dir != "" {
			if lines, err := readLogLines(filepath.Join(dir, j.LogFile)); err == nil {
				j.LinesTotal = len(lines)
			}
		}
		out = append(out, j)
	}
	u.jobsMu.Unlock()
	sort.SliceStable(out, func(i, k int) bool {
		return numericJobID(out[i].ID) > numericJobID(out[k].ID)
	})
	return out
}

func numericJobID(id string) int {
	n, _ := strconv.Atoi(id)
	return n
}

// LogWindow 当前任务日志窗口。before<=0 表示取最新；limit 默认 30、上限 100。
// 没有任务时返回空窗口。
func (u *Updater) LogWindow(before, limit int) LogWindow {
	if u == nil {
		return normalizeWindow(nil, before, limit)
	}
	u.jobsMu.Lock()
	dir := u.effectiveLogDir()
	file := ""
	if u.jobID != "" {
		for _, j := range u.jobs {
			if j.ID == u.jobID {
				file = j.LogFile
				break
			}
		}
	}
	if file == "" && len(u.jobs) > 0 {
		file = u.jobs[len(u.jobs)-1].LogFile
	}
	u.jobsMu.Unlock()
	if dir == "" || file == "" {
		return normalizeWindow(nil, before, limit)
	}
	lines, err := readLogLines(filepath.Join(dir, file))
	if err != nil {
		return normalizeWindow(nil, before, limit)
	}
	return normalizeWindow(lines, before, limit)
}

// JobLogWindow 历史任务日志窗口。任务不存在 / 文件缺失时 ok=false。
func (u *Updater) JobLogWindow(id string, before, limit int) (LogWindow, bool) {
	if u == nil {
		return normalizeWindow(nil, before, limit), false
	}
	u.jobsMu.Lock()
	dir := u.effectiveLogDir()
	file := ""
	for _, j := range u.jobs {
		if j.ID == id {
			file = j.LogFile
			break
		}
	}
	u.jobsMu.Unlock()
	if dir == "" || file == "" {
		return normalizeWindow(nil, before, limit), false
	}
	lines, err := readLogLines(filepath.Join(dir, file))
	if err != nil {
		return normalizeWindow(nil, before, limit), false
	}
	return normalizeWindow(lines, before, limit), true
}

// normalizeWindow 计算 [start,end) 窗口；before<=0 取尾部，before 超过总数时
// 同样回退到尾部（前端游标过期时不至于空白）。
func normalizeWindow(all []string, before, limit int) LogWindow {
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxLogLimit {
		limit = maxLogLimit
	}
	total := len(all)
	end := before
	if end <= 0 || end > total {
		end = total
	}
	if end < 0 {
		end = 0
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	lines := make([]string, end-start)
	copy(lines, all[start:end])
	return LogWindow{
		Start: start,
		End:   end,
		Total: total,
		More:  start > 0,
		Lines: lines,
	}
}

// readLogLines 读取整个日志文件。日志按行写入，单行最长 1MiB。
func readLogLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lines := make([]string, 0, 64)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return lines, err
	}
	return lines, nil
}
