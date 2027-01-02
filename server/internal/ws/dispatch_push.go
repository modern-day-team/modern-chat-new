package ws

import (
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// pushItem 一条消息的离线推送载荷与收件人（已剔除在线用户）。
type pushItem struct {
	payload ginH
	users   []uint
}

// collectPush 只做内存过滤（在线判定），不发查询；无推送配置或无离线用户返回 nil。
func (h *Hub) collectPush(userIDs []uint, msg *model.Message) *pushItem {
	if h.deps == nil || h.deps.Push == nil || !h.deps.Push.Enabled() || h.deps.PushSubs == nil || msg == nil {
		return nil
	}
	offline := make([]uint, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid == 0 || h.IsOnline(uid) {
			continue
		}
		offline = append(offline, uid)
	}
	if len(offline) == 0 {
		return nil
	}
	body := service.PushPreview(msg.Content, msg.MsgType)
	return &pushItem{
		payload: ginH{"title": "ModernChat", "body": body, "convId": msg.ConversationID, "url": "/chat"},
		users:   offline,
	}
}

// flushPush 对一批消息统一查一次订阅（分块），再按消息载荷分发。
//
// 旧实现每条消息一次 `ForUsers(offline)`：一批 50 条消息、每条都有离线成员时
// 就是 50 次 IN 查询。推送是可选能力，但一旦启用，这条路径会与消息速率相乘。
// 这里把整批收件人去重后分块查询，查询次数从 O(消息数) 降到 O(收件人块数)。
func (h *Hub) flushPush(items []*pushItem) {
	if len(items) == 0 || h.deps == nil || h.deps.PushSubs == nil {
		return
	}
	seen := make(map[uint]struct{})
	for _, it := range items {
		for _, uid := range it.users {
			seen[uid] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return
	}
	ids := make([]uint, 0, len(seen))
	for uid := range seen {
		ids = append(ids, uid)
	}
	byUser := make(map[uint][]model.PushSubscription)
	const chunk = 1000
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		subs, err := h.deps.PushSubs.ForUsers(ids[start:end])
		if err != nil {
			slog.Warn("push subscriptions lookup failed", "count", end-start, "err", err.Error())
			continue
		}
		for i := range subs {
			byUser[subs[i].UserID] = append(byUser[subs[i].UserID], subs[i])
		}
	}
	if len(byUser) == 0 {
		return
	}
	jobs := make([]pushJob, 0, len(items))
	for _, it := range items {
		for _, uid := range it.users {
			list, ok := byUser[uid]
			if !ok || len(list) == 0 {
				continue
			}
			jobs = append(jobs, pushJob{payload: it.payload, subs: list})
		}
	}
	if len(jobs) == 0 {
		return
	}
	// 固定 worker 池 + 进程级并发名额：突发消息叠加大量离线收件人时，
	// 不再为每个「消息 × 收件人」各起一个 goroutine 各发一条出网请求。
	sem := h.pushSem
	go runPushJobs(jobs, pushSendWorkers, sem, h.sendPushJob)
}

// pushSendWorkers 单实例同时进行的推送任务上限。
const pushSendWorkers = 8

// pushJob 一次对某个收件人全部订阅的推送任务。
type pushJob struct {
	payload ginH
	subs    []model.PushSubscription
}

// sendPushJob 逐个订阅发送同一条载荷；失效订阅（410 Gone）直接移除。
// 载荷只序列化一次，多订阅复用同一 body，减少 CPU 与内存分配。
func (h *Hub) sendPushJob(job pushJob) {
	if h.deps == nil || h.deps.Push == nil || !h.deps.Push.Enabled() || len(job.subs) == 0 {
		return
	}
	body, err := json.Marshal(job.payload)
	if err != nil {
		slog.Warn("push payload marshal failed", "err", err.Error())
		return
	}
	for i := range job.subs {
		if err := h.deps.Push.SendBody(&job.subs[i], body); err != nil {
			if errors.Is(err, service.ErrPushGone) {
				_ = h.deps.PushSubs.Remove(job.subs[i].Endpoint)
			} else {
				slog.Warn("push send failed", "uid", job.subs[i].UserID, "err", err.Error())
			}
		}
	}
}

// runPushJobs 用最多 workers 个 worker 消费任务队列，返回时全部任务已执行完。
// sem 不为 nil 时每个 worker 先占一个进程级并发名额（容量 pushSendWorkers），
// 占不到（其它批次已占满）则本批退化为串行执行，保证跨批总并发仍有界、
// 且不会为任务数无界地起 goroutine。
func runPushJobs(jobs []pushJob, workers int, sem chan struct{}, send func(pushJob)) {
	if len(jobs) == 0 {
		return
	}
	if workers <= 0 {
		workers = 1
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	acquired := 0
	if sem == nil {
		acquired = workers
	} else {
		for acquired < workers {
			select {
			case sem <- struct{}{}:
				acquired++
			default:
				goto launch
			}
		}
	}

launch:
	if acquired == 0 {
		for _, job := range jobs {
			send(job)
		}
		return
	}
	ch := make(chan pushJob)
	var wg sync.WaitGroup
	wg.Add(acquired)
	for i := 0; i < acquired; i++ {
		go func() {
			defer wg.Done()
			if sem != nil {
				defer func() { <-sem }()
			}
			for job := range ch {
				send(job)
			}
		}()
	}
	for _, job := range jobs {
		ch <- job
	}
	close(ch)
	wg.Wait()
}

// notifyPush 单条消息推送（DispatchNow / 未批量路径）：等价于 collect + flush。
func (h *Hub) notifyPush(userIDs []uint, msg *model.Message) {
	if it := h.collectPush(userIDs, msg); it != nil {
		h.flushPush([]*pushItem{it})
	}
}
