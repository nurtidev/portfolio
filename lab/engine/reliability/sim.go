package reliability

import (
	"math/rand/v2"
	"slices"
	"strconv"
)

// Sim is one implementation (naive or reliable) running in the model world.
// It is not safe for concurrent use; Pair drives two of them in lockstep.
type Sim struct {
	mode Mode
	tm   Timing
	now  int
	rng  *rand.Rand // network jitter only; arrivals and chaos come from the Pair

	// client
	ops     []*op
	waiting []*op // sent, no answer yet
	reqs    []*request

	// API
	apiQueue []*request
	apiBusy  []*request

	// DB
	tasks  []*task
	outbox []*outboxRow

	// broker
	brokerManualDown bool
	brokerDownUntil  int
	brokerWasUp      bool
	pubs             []*publish
	queue            []*message
	unacked          []*unacked
	rr               int // round-robin start for deliveries

	workers []*worker

	// external system
	extSlowManual bool
	extSlowUntil  int
	extWasSlow    bool
	cmds          []*command // travelling to the external system
	executing     []*command
	replies       []*reply

	armed map[Fault]int

	nextTask, nextMsg, nextCmd int
	scanID                     int
	m                          Metrics
	waits                      []int // ring of recent end-to-end waits, ticks
	waitPos                    int
	events                     []Event
}

// Metrics are the counters on the scoreboard. Lost and Dups are ground truth
// computed by the audit, not by the implementation under test.
type Metrics struct {
	Accepted   int     `json:"accepted"`  // operations the system took responsibility for
	Done       int     `json:"done"`      // operations executed by the external system
	Lost       int     `json:"lost"`      // accepted, never executed and nothing will ever execute them
	Dups       int     `json:"dups"`      // extra executions beyond the first
	Reconcile  int     `json:"rec"`       // tasks waiting for reconciliation now
	Reconciled int     `json:"recd"`      // tasks resolved by reconciliation
	Deduped    int     `json:"dedup"`     // repeats absorbed by a key, lease or status check
	InFlight   int     `json:"inflight"`  // accepted, not executed, not lost
	P95        float64 `json:"p95"`       // seconds from first request to execution, recent ops
	Outbox     int     `json:"outbox"`    // rows not yet published
	Queue      int     `json:"queue"`     // messages in the broker
	APIQueue   int     `json:"apiq"`      // requests waiting or being handled
	Executing  int     `json:"executing"` // commands the external system is working on
}

const waitWindow = 200

// NewSim builds one side. Pair is the usual entry point.
func NewSim(mode Mode, cfg Config) *Sim {
	cfg.normalize()
	s := &Sim{
		mode:        mode,
		tm:          cfg.Timing,
		rng:         rand.New(rand.NewPCG(cfg.Seed, 0x9e3779b97f4a7c15^uint64(mode))),
		armed:       map[Fault]int{},
		nextTask:    1,
		nextMsg:     1,
		nextCmd:     1,
		brokerWasUp: true,
	}
	for i := 0; i < cfg.Workers; i++ {
		s.workers = append(s.workers, &worker{idx: i})
	}
	return s
}

func (s *Sim) Mode() Mode { return s.mode }
func (s *Sim) Now() int   { return s.now }

func (s *Sim) brokerUp() bool { return !s.brokerManualDown && s.now >= s.brokerDownUntil }
func (s *Sim) extSlow() bool  { return s.extSlowManual || s.now < s.extSlowUntil }

func (s *Sim) netExt() int {
	return s.tm.NetExtMin + s.rng.IntN(s.tm.NetExtMax-s.tm.NetExtMin+1)
}

// take consumes one armed fault of kind f.
func (s *Sim) take(f Fault) bool {
	if s.armed[f] > 0 {
		s.armed[f]--
		return true
	}
	return false
}

// ── inputs ────────────────────────────────────────────────────────────────

// Submit is a brand-new operation from the client. Ids come from the Pair so
// both sides see the same operations.
func (s *Sim) Submit(id int) {
	o := &op{id: id, firstSent: s.now, firstExec: -1}
	s.ops = append(s.ops, o)
	s.waiting = append(s.waiting, o)
	s.send(o, false)
}

func (s *Sim) send(o *op, manual bool) {
	o.attempts++
	o.lastSent = s.now
	s.reqs = append(s.reqs, &request{op: o, attempt: o.attempts, sentAt: s.now, arriveAt: s.now + s.tm.NetClient, manual: manual})
}

// Inject applies a fault: armable ones wait for their moment, ClientRetry acts
// now. Spike is handled by the Pair (it needs shared operation ids).
func (s *Sim) Inject(f Fault) {
	switch {
	case f == ClientRetry:
		s.clientRetry()
	case f.armable():
		s.armed[f]++
	}
}

// Armed reports pending one-shot faults.
func (s *Sim) Armed() map[Fault]int {
	out := map[Fault]int{}
	for k, v := range s.armed {
		if v > 0 {
			out[k] = v
		}
	}
	return out
}

func (s *Sim) clientRetry() {
	// The latest operation the client already sent: a user pressing the
	// button twice, a mobile app resending after a network blip.
	for i := len(s.ops) - 1; i >= 0; i-- {
		o := s.ops[i]
		if o.responded || len(o.tasks) > 0 {
			s.emit(evClientRetry, lvInfo, nil, 0, o.id)
			s.send(o, true)
			return
		}
	}
}

// SetBrokerDown toggles a manual broker outage.
func (s *Sim) SetBrokerDown(v bool) { s.brokerManualDown = v }

// BrokerOutage takes the broker down for d ticks (chaos).
func (s *Sim) BrokerOutage(d int) {
	if until := s.now + d; until > s.brokerDownUntil {
		s.brokerDownUntil = until
	}
}

// SetExtSlow toggles a manual slowdown of the external system.
func (s *Sim) SetExtSlow(v bool) { s.extSlowManual = v }

// ExtSlowFor makes the external system slow for d ticks (chaos).
func (s *Sim) ExtSlowFor(d int) {
	if until := s.now + d; until > s.extSlowUntil {
		s.extSlowUntil = until
	}
}

// Calm clears every fault: used by tests before draining.
func (s *Sim) Calm() {
	s.brokerManualDown = false
	s.brokerDownUntil = 0
	s.extSlowManual = false
	s.extSlowUntil = 0
	clear(s.armed)
}

// ── tick ──────────────────────────────────────────────────────────────────

// Tick advances the model by one tick.
func (s *Sim) Tick() {
	s.now++
	s.toggles()
	s.clientTick()
	s.apiTick()
	s.relayTick()
	s.brokerTick()
	s.workersTick()
	s.extTick()
	if s.mode == Reliable {
		s.heartbeat()
		if s.now%s.tm.SweepEvery == 0 {
			s.sweep()
		}
		if s.now%s.tm.ReconcileEvery == 0 {
			s.reconcile()
		}
	}
	if s.now%s.tm.ScanEvery == 0 {
		s.Audit()
	}
}

func (s *Sim) toggles() {
	up := s.brokerUp()
	if up != s.brokerWasUp {
		if up {
			s.emit(evBrokerUp, lvInfo, nil, 0, 0)
			if n := s.unsent(); s.mode == Reliable && n > 0 {
				s.emit(evOutboxDrain, lvGood, nil, 0, n)
			}
		} else {
			s.emit(evBrokerDown, lvWarn, nil, 0, 0)
		}
		s.brokerWasUp = up
	}
	slow := s.extSlow()
	if slow != s.extWasSlow {
		if slow {
			s.emit(evExtSlow, lvWarn, nil, 0, 0)
		} else {
			s.emit(evExtNormal, lvInfo, nil, 0, 0)
		}
		s.extWasSlow = slow
	}
}

// split moves the items matching due out of *xs, keeping order, and returns
// them. Callbacks may then append to *xs safely.
func split[T any](xs *[]T, due func(T) bool) []T {
	var out []T
	keep := (*xs)[:0]
	for _, x := range *xs {
		if due(x) {
			out = append(out, x)
		} else {
			keep = append(keep, x)
		}
	}
	clear((*xs)[len(keep):])
	*xs = keep
	return out
}

// ── client ────────────────────────────────────────────────────────────────

func (s *Sim) clientTick() {
	for _, r := range split(&s.reqs, func(r *request) bool { return r.arriveAt <= s.now }) {
		s.apiQueue = append(s.apiQueue, r)
	}
	keep := s.waiting[:0]
	for _, o := range s.waiting {
		switch {
		case o.responded:
			continue
		case s.now-o.lastSent >= s.tm.ClientTimeout:
			if o.attempts >= s.tm.ClientMaxAttempts {
				s.emit(evClientGaveUp, lvWarn, nil, 0, o.id)
				continue
			}
			s.send(o, false)
			s.emit(evClientTimeout, lvWarn, nil, 0, o.id)
		}
		keep = append(keep, o)
	}
	clear(s.waiting[len(keep):])
	s.waiting = keep
}

// ── API ───────────────────────────────────────────────────────────────────

func (s *Sim) apiTick() {
	for _, r := range split(&s.apiBusy, func(r *request) bool { return r.doneAt <= s.now }) {
		s.handle(r)
	}
	for len(s.apiBusy) < s.tm.APISlots && len(s.apiQueue) > 0 {
		r := s.apiQueue[0]
		s.apiQueue = s.apiQueue[1:]
		r.doneAt = s.now + s.tm.APISvc
		s.apiBusy = append(s.apiBusy, r)
	}
}

func (s *Sim) handle(r *request) {
	o := r.op
	o.responded = true
	if s.mode == Reliable {
		// INSERT ... ON CONFLICT (op_key) DO NOTHING, in the same transaction
		// as the outbox row.
		if len(o.tasks) > 0 {
			s.m.Deduped++
			s.emit(evDedupAPI, lvGood, o.tasks[0], 0, 0)
			return
		}
		t := s.newTask(o)
		s.outbox = append(s.outbox, &outboxRow{task: t})
		return
	}
	// Naive: no key, so every request is a new task...
	t := s.newTask(o)
	if t.copy > 1 {
		s.emit(evNaiveDupTask, lvBad, t, 0, 0)
	}
	// ...and the publish is a second, separate step whose error is logged
	// and swallowed: the client already gets "200 OK".
	if !s.brokerUp() {
		s.emit(evPublishLost, lvBad, t, 0, 0)
		return
	}
	s.pubs = append(s.pubs, &publish{task: t, sentAt: s.now, arriveAt: s.now + s.tm.NetBroker})
}

func (s *Sim) newTask(o *op) *task {
	t := &task{id: s.nextTask, op: o, copy: len(o.tasks) + 1, leaseOwner: -1, createdAt: s.now}
	s.nextTask++
	o.tasks = append(o.tasks, t)
	s.tasks = append(s.tasks, t)
	if t.copy == 1 {
		s.m.Accepted++
	}
	s.emit(evAccepted, lvTrace, t, 0, 0)
	return t
}

// ── outbox relay ──────────────────────────────────────────────────────────

func (s *Sim) unsent() int {
	n := 0
	for _, r := range s.outbox {
		if !r.inflight {
			n++
		}
	}
	return n
}

func (s *Sim) relayTick() {
	if s.mode != Reliable || s.now%s.tm.RelayEvery != 0 {
		return
	}
	if !s.brokerUp() {
		if n := s.unsent(); n > 0 && s.now%(s.tm.RelayEvery*15) == 0 {
			s.emit(evOutboxHold, lvGood, nil, 0, n)
		}
		return
	}
	sent := 0
	for _, row := range s.outbox {
		if sent == s.tm.RelayBatch {
			break
		}
		if row.inflight {
			continue
		}
		row.inflight = true
		s.pubs = append(s.pubs, &publish{task: row.task, row: row, sentAt: s.now, arriveAt: s.now + s.tm.NetBroker})
		sent++
	}
}

// ── broker ────────────────────────────────────────────────────────────────

func (s *Sim) brokerTick() {
	up := s.brokerUp()
	for _, p := range split(&s.pubs, func(p *publish) bool { return p.arriveAt <= s.now }) {
		if !up {
			if p.row != nil {
				p.row.inflight = false // not acked by the broker: the relay will retry
			} else {
				s.emit(evPublishLost, lvBad, p.task, 0, 0)
			}
			continue
		}
		s.queue = append(s.queue, s.newMsg(p.task, false))
		if p.row != nil {
			s.outbox = slices.DeleteFunc(s.outbox, func(r *outboxRow) bool { return r == p.row })
		}
	}
	if !up {
		return
	}
	// At-least-once: a message whose consumer died (or whose ack was lost)
	// goes back to the head of the queue.
	var back []*message
	for _, u := range split(&s.unacked, func(u *unacked) bool { return u.orphanAt >= 0 && s.now >= u.orphanAt }) {
		m := s.newMsg(u.m.task, true)
		back = append(back, m)
		s.emit(evRedeliver, lvInfo, u.m.task, 0, 0)
	}
	if len(back) > 0 {
		s.queue = append(back, s.queue...)
	}
	n := len(s.workers)
	for i := 0; i < n && len(s.queue) > 0; i++ {
		w := s.workers[(s.rr+i)%n]
		if w.ph != phIdle {
			continue
		}
		m := s.queue[0]
		s.queue = s.queue[1:]
		s.deliver(w, m)
		if s.take(DupDelivery) {
			s.emit(evDupDelivery, lvWarn, m.task, 0, 0)
			cp := s.newMsg(m.task, true)
			if other := s.idleWorkerExcept(w); other != nil {
				s.deliver(other, cp)
			} else {
				s.queue = append([]*message{cp}, s.queue...)
			}
		}
	}
	s.rr = (s.rr + 1) % n
}

func (s *Sim) newMsg(t *task, dup bool) *message {
	m := &message{id: s.nextMsg, task: t, dup: dup}
	s.nextMsg++
	return m
}

func (s *Sim) idleWorkerExcept(x *worker) *worker {
	for _, w := range s.workers {
		if w != x && w.ph == phIdle {
			return w
		}
	}
	return nil
}

func (s *Sim) deliver(w *worker, m *message) {
	u := &unacked{m: m, worker: w.idx, inc: w.inc, orphanAt: -1}
	s.unacked = append(s.unacked, u)
	w.m, w.u, w.t, w.cmd, w.tries = m, u, nil, nil, 0
	s.setPhase(w, phRecv, s.tm.NetWorker)
}

func (s *Sim) ack(w *worker) {
	if u := w.u; u != nil {
		if s.brokerUp() {
			s.unacked = slices.DeleteFunc(s.unacked, func(x *unacked) bool { return x == u })
		} else {
			// The ack never reached the broker: it will redeliver later.
			u.orphanAt = s.now + s.tm.BrokerSession
			s.emit(evAckLost, lvInfo, u.m.task, w.idx+1, 0)
		}
	}
	s.idle(w)
}

// ── workers ───────────────────────────────────────────────────────────────

func (s *Sim) setPhase(w *worker, ph phase, d int) {
	w.ph, w.since, w.until = ph, s.now, s.now+d
}

func (s *Sim) idle(w *worker) {
	w.ph, w.m, w.u, w.t, w.cmd, w.tries = phIdle, nil, nil, nil, nil, 0
	w.since, w.until = s.now, s.now
}

func (s *Sim) crash(w *worker, kind string) {
	var t *task
	if w.m != nil {
		t = w.m.task
	}
	s.emit(kind, lvWarn, t, w.idx+1, 0)
	if w.u != nil {
		w.u.orphanAt = s.now + s.tm.BrokerSession // connection drops; broker notices later
	}
	w.inc++
	w.m, w.u, w.t, w.cmd, w.tries = nil, nil, nil, nil, 0
	s.setPhase(w, phDown, s.tm.WorkerRestart)
}

func (s *Sim) workersTick() {
	for _, w := range s.workers {
		if w.ph == phIdle || s.now < w.until {
			continue
		}
		switch w.ph {
		case phDown:
			s.idle(w)
			s.emit(evWorkerUp, lvInfo, nil, w.idx+1, 0)
		case phRecv:
			s.onReceived(w)
		case phLease:
			s.onLeased(w)
		case phIntent:
			s.onIntent(w)
		case phWait:
			s.onTimeout(w)
		case phSave:
			s.onSaved(w)
		case phMarkRec:
			s.onMarkedRec(w)
		}
	}
}

func (s *Sim) onReceived(w *worker) {
	if s.mode == Reliable {
		s.setPhase(w, phLease, s.tm.DBOp)
		return
	}
	t := w.m.task
	if s.take(CrashBeforeCmd) || s.take(CrashMidSend) {
		s.crash(w, evCrashBefore)
		return
	}
	t.status = stProcessing
	w.t = t
	s.sendCmd(w)
}

// onLeased commits the lease: one atomic UPDATE ... WHERE status = 'pending'
// OR (status = 'leased' AND lease_until < now()).
func (s *Sim) onLeased(w *worker) {
	t := w.m.task
	switch {
	case t.status == stDone:
		s.m.Deduped++
		s.emit(evSkipDone, lvGood, t, w.idx+1, 0)
		s.ack(w)
	case t.status == stPending, t.status == stLeased && t.leaseUntil < s.now:
		t.status, t.leaseOwner, t.leaseUntil = stLeased, w.idx, s.now+s.tm.LeaseTTL
		w.t = t
		if s.take(CrashBeforeCmd) {
			s.crash(w, evCrashBefore)
			return
		}
		s.setPhase(w, phIntent, s.tm.DBOp)
	case t.status == stLeased, t.status == stSending:
		s.m.Deduped++
		s.emit(evSkipBusy, lvGood, t, w.idx+1, t.leaseOwner+1)
		s.ack(w)
	default: // stReconcile
		s.m.Deduped++
		s.emit(evSkipRec, lvGood, t, w.idx+1, 0)
		s.ack(w)
	}
}

// onIntent records "about to send" before anything leaves the process.
func (s *Sim) onIntent(w *worker) {
	t := w.t
	t.status, t.sentAt = stSending, s.now
	if s.take(CrashMidSend) {
		s.crash(w, evCrashMid)
		return
	}
	s.sendCmd(w)
}

func (s *Sim) sendCmd(w *worker) {
	t := w.t
	w.tries++
	c := &command{
		id: s.nextCmd, task: t, worker: w.idx, inc: w.inc, key: s.mode == Reliable,
		attempt: w.tries, sentAt: s.now, arriveAt: s.now + s.netExt(),
	}
	s.nextCmd++
	if s.take(CmdLost) {
		c.lost = true
		s.emit(evCmdLost, lvWarn, t, w.idx+1, 0)
	}
	s.cmds = append(s.cmds, c)
	w.cmd = c
	s.setPhase(w, phWait, s.tm.CmdTimeout)
	if s.take(CrashAfterCmd) {
		s.crash(w, evCrashAfter)
	}
}

func (s *Sim) onReply(w *worker) {
	if s.take(CrashBeforeSave) {
		s.crash(w, evCrashSave)
		return
	}
	s.setPhase(w, phSave, s.tm.DBOp)
}

func (s *Sim) onSaved(w *worker) {
	t := w.t
	t.status, t.leaseOwner = stDone, -1
	s.emit(evDone, lvTrace, t, w.idx+1, 0)
	s.ack(w)
}

func (s *Sim) onTimeout(w *worker) {
	t := w.t
	if s.mode == Reliable {
		// Unknown outcome: never resend. Hand it to reconciliation.
		s.setPhase(w, phMarkRec, s.tm.DBOp)
		return
	}
	if w.tries < s.tm.NaiveMaxAttempts {
		s.emit(evNaiveRetry, lvWarn, t, w.idx+1, w.tries+1)
		s.sendCmd(w)
		return
	}
	t.status = stFailed
	s.emit(evNaiveGiveUp, lvBad, t, w.idx+1, 0)
	s.ack(w)
}

func (s *Sim) onMarkedRec(w *worker) {
	t := w.t
	t.status, t.leaseOwner = stReconcile, -1
	s.emit(evTimeoutRec, lvGood, t, w.idx+1, 0)
	s.ack(w)
}

// heartbeat renews leases of live workers.
func (s *Sim) heartbeat() {
	for _, w := range s.workers {
		if t := w.t; t != nil && w.ph != phDown && t.leaseOwner == w.idx && (t.status == stLeased || t.status == stSending) {
			t.leaseUntil = s.now + s.tm.LeaseTTL
		}
	}
}

// ── external system ───────────────────────────────────────────────────────

func (s *Sim) extTick() {
	for _, c := range split(&s.cmds, func(c *command) bool { return c.arriveAt <= s.now }) {
		if c.lost {
			continue
		}
		proc := s.tm.ExtProc
		if s.extSlow() {
			proc = s.tm.ExtProcSlow
		}
		c.execAt = s.now + proc
		s.executing = append(s.executing, c)
		if c.key && c.task.op.ext == extUnknown {
			c.task.op.ext = extInProgress
		}
	}
	for _, c := range split(&s.executing, func(c *command) bool { return c.execAt <= s.now }) {
		o := c.task.op
		o.execs++
		if o.execs == 1 {
			o.firstExec = s.now
			s.m.Done++
			s.recordWait(s.now - o.firstSent)
		} else {
			s.m.Dups++
			s.emit(evDouble, lvBad, nil, c.worker+1, o.execs)
			s.events[len(s.events)-1].Task = strconv.Itoa(o.id) // the operation, not the task copy
		}
		if c.key {
			o.ext = extExecuted
		}
		r := &reply{cmd: c, sentAt: s.now, arriveAt: s.now + s.netExt()}
		if s.take(LinkDrop) {
			r.lost = true
			s.emit(evLinkDrop, lvWarn, c.task, c.worker+1, 0)
		}
		s.replies = append(s.replies, r)
	}
	for _, r := range split(&s.replies, func(r *reply) bool { return r.arriveAt <= s.now }) {
		if r.lost {
			continue
		}
		c := r.cmd
		w := s.workers[c.worker]
		if w.inc == c.inc && w.ph == phWait && w.cmd == c {
			s.onReply(w)
		} else if w.inc == c.inc {
			s.emit(evLateReply, lvInfo, c.task, c.worker+1, 0)
		}
	}
}

func (s *Sim) recordWait(d int) {
	if len(s.waits) < waitWindow {
		s.waits = append(s.waits, d)
		return
	}
	s.waits[s.waitPos] = d
	s.waitPos = (s.waitPos + 1) % waitWindow
}

// ── recovery (reliable only) ──────────────────────────────────────────────

// sweep handles leases of workers that stopped heartbeating.
func (s *Sim) sweep() {
	for _, t := range s.tasks {
		if t.leaseUntil >= s.now {
			continue
		}
		switch t.status {
		case stLeased: // the command was never sent: safe to run again
			t.status, t.leaseOwner = stPending, -1
			s.outbox = append(s.outbox, &outboxRow{task: t})
			s.emit(evLeaseRequeue, lvGood, t, 0, 0)
		case stSending: // the command may be out: do not resend
			t.status, t.leaseOwner = stReconcile, -1
			s.emit(evLeaseRec, lvGood, t, 0, 0)
		}
	}
}

// reconcile asks the external system what it knows about the operation key.
func (s *Sim) reconcile() {
	for _, t := range s.tasks {
		if t.status != stReconcile || s.now-t.sentAt < s.tm.ReconcileMinAge {
			continue
		}
		switch t.op.ext {
		case extExecuted:
			t.status = stDone
			s.m.Reconciled++
			s.emit(evRecExecuted, lvGood, t, 0, 0)
		case extInProgress:
			if !t.recNoted {
				t.recNoted = true
				s.emit(evRecPending, lvInfo, t, 0, 0)
			}
		default: // the external system never saw it: safe to send again
			t.status, t.recNoted = stPending, false
			s.m.Reconciled++
			s.outbox = append(s.outbox, &outboxRow{task: t})
			s.emit(evRecRequeue, lvGood, t, 0, 0)
		}
	}
}

// ── audit ─────────────────────────────────────────────────────────────────

// Audit recomputes the ground-truth counters. An accepted operation is lost
// when the external system never executed it and nothing in the system can
// still lead to its execution: no request, outbox row, message, worker or
// recovery process refers to it.
func (s *Sim) Audit() {
	s.scanID++
	id := s.scanID
	mark := func(t *task) {
		if t != nil {
			t.seen = id
		}
	}
	for _, r := range s.reqs {
		r.op.seenReq = id
	}
	for _, r := range s.apiQueue {
		r.op.seenReq = id
	}
	for _, r := range s.apiBusy {
		r.op.seenReq = id
	}
	for _, o := range s.waiting {
		if !o.responded && o.attempts < s.tm.ClientMaxAttempts {
			o.seenReq = id
		}
	}
	for _, r := range s.outbox {
		mark(r.task)
	}
	for _, p := range s.pubs {
		mark(p.task)
	}
	for _, m := range s.queue {
		mark(m.task)
	}
	for _, u := range s.unacked {
		mark(u.m.task)
	}
	for _, w := range s.workers {
		if w.m != nil {
			mark(w.m.task)
		}
		mark(w.t)
	}
	for _, c := range s.cmds {
		if !c.lost {
			mark(c.task)
		}
	}
	for _, c := range s.executing {
		mark(c.task)
	}
	rec := 0
	for _, t := range s.tasks {
		if t.status == stReconcile {
			rec++
		}
		if s.mode == Reliable && (t.status == stLeased || t.status == stSending || t.status == stReconcile) {
			mark(t) // the sweeper or the reconciler owns it
		}
	}
	lost := 0
	for _, o := range s.ops {
		if len(o.tasks) == 0 || o.execs > 0 || o.seenReq == id {
			continue
		}
		alive := false
		for _, t := range o.tasks {
			if t.seen == id {
				alive = true
				break
			}
		}
		if !alive {
			lost++
		}
	}
	s.m.Lost = lost
	s.m.Reconcile = rec
}

// Metrics returns the counters, with derived fields filled in.
func (s *Sim) Metrics() Metrics {
	m := s.m
	m.InFlight = m.Accepted - m.Done - m.Lost
	if m.InFlight < 0 {
		m.InFlight = 0
	}
	m.Outbox = s.unsent()
	m.Queue = len(s.queue)
	m.APIQueue = len(s.apiQueue) + len(s.apiBusy)
	m.Executing = len(s.executing)
	if len(s.waits) > 0 {
		w := slices.Clone(s.waits)
		slices.Sort(w)
		idx := (len(w)*95+99)/100 - 1
		m.P95 = float64(w[idx]*TickMS) / 1000
	}
	return m
}

// Quiescent reports that nothing is moving: every request answered or
// abandoned, every message handled, no worker busy, no reconciliation left.
func (s *Sim) Quiescent() bool {
	if len(s.reqs)+len(s.apiQueue)+len(s.apiBusy)+len(s.outbox)+len(s.pubs)+len(s.queue)+len(s.unacked)+len(s.cmds)+len(s.executing)+len(s.replies) > 0 {
		return false
	}
	for _, o := range s.waiting {
		if !o.responded {
			return false
		}
	}
	for _, w := range s.workers {
		if w.ph != phIdle && w.ph != phDown {
			return false
		}
	}
	for _, t := range s.tasks {
		if t.status == stLeased || t.status == stSending || t.status == stReconcile {
			return false
		}
	}
	return true
}

// Executions returns how many times the external system executed each
// operation id, for tests and the audit trail.
func (s *Sim) Executions() map[int]int {
	out := make(map[int]int, len(s.ops))
	for _, o := range s.ops {
		out[o.id] = o.execs
	}
	return out
}

// AcceptedOps lists ids of operations the system took responsibility for.
func (s *Sim) AcceptedOps() []int {
	var ids []int
	for _, o := range s.ops {
		if len(o.tasks) > 0 {
			ids = append(ids, o.id)
		}
	}
	return ids
}
