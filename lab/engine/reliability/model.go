// Package reliability models a task-processing pipeline under failures and
// compares two implementations of it on the same input and the same faults:
//
//	client → API → DB (tasks + outbox) → outbox relay → broker → workers → external system
//
// Naive: the API writes the task and then publishes to the broker as a second,
// separate step (an error is swallowed); requests carry no operation key; a
// worker calls the external system and retries on timeout.
//
// Reliable: the API writes the task and an outbox row in one transaction under
// a unique operation key; a relay publishes the outbox; a worker takes a lease
// on the task, records its intent before sending the command, never resends a
// command whose outcome is unknown and hands such tasks to reconciliation,
// which asks the external system for the status of the operation key.
//
// The broker delivers at least once (redelivery after a consumer dies,
// duplicates on demand). PostgreSQL and Kafka are not embedded: the DB is a
// model with atomic single-row updates and transactions, the broker is a model
// of a durable at-least-once queue. The simulation is discrete (one tick =
// 100 ms of model time) and fully deterministic for a given seed.
package reliability

import "strconv"

// TickMS is how many milliseconds of model time one tick represents.
const TickMS = 100

// Mode selects the implementation under test.
type Mode uint8

const (
	Naive Mode = iota
	Reliable
)

func (m Mode) String() string {
	if m == Reliable {
		return "reliable"
	}
	return "naive"
}

// ParseMode accepts "naive" or "reliable".
func ParseMode(s string) (Mode, bool) {
	switch s {
	case "naive":
		return Naive, true
	case "reliable":
		return Reliable, true
	}
	return Naive, false
}

// Timing holds every latency and period of the model, in ticks.
type Timing struct {
	NetClient         int // client → API
	APISvc            int // API handler time (DB transaction included)
	APISlots          int // concurrent API handlers
	NetBroker         int // API/relay → broker
	RelayEvery        int // outbox relay poll period
	RelayBatch        int // rows published per poll
	NetWorker         int // broker → worker
	DBOp              int // one DB write (lease, intent, result)
	NetExtMin         int // worker ↔ external system, min
	NetExtMax         int // worker ↔ external system, max
	ExtProc           int // external system work per command
	ExtProcSlow       int // ... when it is slow
	CmdTimeout        int // worker waits this long for a reply
	LeaseTTL          int // lease length; renewed by heartbeats while alive
	SweepEvery        int // expired-lease sweeper period
	ReconcileEvery    int // reconciler period
	ReconcileMinAge   int // reconcile only commands older than this (> max network delay)
	WorkerRestart     int // a crashed worker is back after this
	BrokerSession     int // broker notices a dead consumer / lost ack after this
	ClientTimeout     int // client resends after this
	ClientMaxAttempts int // client gives up after this many attempts
	NaiveMaxAttempts  int // naive worker command attempts before giving up
	ScanEvery         int // ground-truth audit period
}

// DefaultTiming is tuned so a single task takes about two seconds end to end:
// slow enough to watch, fast enough to feel live.
func DefaultTiming() Timing {
	return Timing{
		NetClient:         3,
		APISvc:            2,
		APISlots:          2,
		NetBroker:         3,
		RelayEvery:        2,
		RelayBatch:        6,
		NetWorker:         3,
		DBOp:              1,
		NetExtMin:         3,
		NetExtMax:         4,
		ExtProc:           6,
		ExtProcSlow:       45,
		CmdTimeout:        25,
		LeaseTTL:          20,
		SweepEvery:        5,
		ReconcileEvery:    10,
		ReconcileMinAge:   20,
		WorkerRestart:     30,
		BrokerSession:     15,
		ClientTimeout:     15,
		ClientMaxAttempts: 3,
		NaiveMaxAttempts:  3,
		ScanEvery:         5,
	}
}

// Config configures a Pair (and both of its simulations).
type Config struct {
	Workers int     `json:"workers"` // 1..MaxWorkers
	Rate    float64 `json:"rate"`    // mean new operations per tick
	Seed    uint64  `json:"seed"`
	View    string  `json:"view"` // "naive" | "reliable": which side the frame shows
	Timing  Timing  `json:"-"`
}

// MaxWorkers bounds the number of workers (the diagram has room for five).
const MaxWorkers = 5

// DefaultConfig: three workers, one new operation every 2 s on average.
func DefaultConfig() Config {
	return Config{Workers: 3, Rate: 0.05, Seed: 42, View: "reliable", Timing: DefaultTiming()}
}

func (c *Config) normalize() {
	if c.Workers < 1 {
		c.Workers = 1
	}
	if c.Workers > MaxWorkers {
		c.Workers = MaxWorkers
	}
	if c.Rate < 0 {
		c.Rate = 0
	}
	if c.Rate > 1 {
		c.Rate = 1
	}
	if c.Timing == (Timing{}) {
		c.Timing = DefaultTiming()
	}
	if _, ok := ParseMode(c.View); !ok {
		c.View = "reliable"
	}
}

// Fault is a one-shot failure. It is armed and fires at the next moment it
// applies to (e.g. the next worker that is about to send a command), so a
// button press always produces a visible effect.
type Fault string

const (
	CrashBeforeCmd  Fault = "crash_before_cmd"  // worker dies after taking the task, before the command
	CrashMidSend    Fault = "crash_mid_send"    // reliable: after the intent record, before the command leaves
	CrashAfterCmd   Fault = "crash_after_cmd"   // worker dies right after sending the command
	CrashBeforeSave Fault = "crash_before_save" // worker got the reply, dies before saving it
	LinkDrop        Fault = "link_drop"         // the reply to an executed command is lost
	CmdLost         Fault = "cmd_lost"          // the command itself is lost on the way
	DupDelivery     Fault = "dup_delivery"      // broker delivers the next message twice
	ClientRetry     Fault = "client_retry"      // client repeats its latest request (same operation)
	Spike           Fault = "spike"             // burst of new operations
)

// Faults lists every fault in a stable order (UI buttons, chaos, tests).
var Faults = []Fault{CrashBeforeCmd, CrashMidSend, CrashAfterCmd, CrashBeforeSave, LinkDrop, CmdLost, DupDelivery, ClientRetry, Spike}

// armable faults wait for their moment; the rest act immediately.
func (f Fault) armable() bool {
	switch f {
	case CrashBeforeCmd, CrashMidSend, CrashAfterCmd, CrashBeforeSave, LinkDrop, CmdLost, DupDelivery:
		return true
	}
	return false
}

func (f Fault) valid() bool {
	for _, x := range Faults {
		if x == f {
			return true
		}
	}
	return false
}

// SpikeSize is how many operations a Spike adds, over SpikeTicks ticks.
const (
	SpikeSize  = 30
	SpikeTicks = 6
)

type taskStatus uint8

const (
	stPending    taskStatus = iota
	stLeased                // reliable: a worker holds the lease, command not sent
	stSending               // reliable: intent recorded, command may be out
	stReconcile             // reliable: outcome unknown, waiting for reconciliation
	stDone                  // result saved
	stFailed                // naive: worker gave up
	stProcessing            // naive: picked by a worker, nothing recorded
)

// op is one business operation as the client sees it: "call this person",
// "charge this payment". It is the ground truth the audit checks against.
type op struct {
	id        int
	firstSent int
	lastSent  int
	attempts  int
	responded bool
	tasks     []*task
	execs     int // how many times the external system executed it
	firstExec int
	ext       extState // what the external system knows by operation key
	seenReq   int      // audit stamp: a request for this op is still in flight
}

type extState uint8

const (
	extUnknown extState = iota
	extInProgress
	extExecuted
)

type task struct {
	id         int
	op         *op
	copy       int // naive: 2nd, 3rd... task created for the same operation
	status     taskStatus
	leaseOwner int
	leaseUntil int
	sentAt     int
	createdAt  int
	recNoted   bool // reconciliation "still running" already reported
	seen       int  // audit stamp
}

func (t *task) label() string {
	if t.copy <= 1 {
		return strconv.Itoa(t.op.id)
	}
	return strconv.Itoa(t.op.id) + "·" + strconv.Itoa(t.copy)
}

type request struct {
	op       *op
	attempt  int
	sentAt   int
	arriveAt int
	doneAt   int
	manual   bool
}

type outboxRow struct {
	task     *task
	inflight bool
}

type publish struct {
	task     *task
	row      *outboxRow // nil: naive direct publish
	sentAt   int
	arriveAt int
}

type message struct {
	id   int
	task *task
	dup  bool // a redelivery or a duplicate copy
}

type unacked struct {
	m        *message
	worker   int
	inc      int
	orphanAt int // -1 while the consumer is alive and has not lost its ack
}

type command struct {
	id       int
	task     *task
	worker   int
	inc      int
	key      bool
	attempt  int
	sentAt   int
	arriveAt int
	execAt   int
	lost     bool
}

type reply struct {
	cmd      *command
	sentAt   int
	arriveAt int
	lost     bool
}

type phase uint8

const (
	phIdle    phase = iota
	phRecv          // message travelling from the broker
	phLease         // reliable: DB write taking the lease
	phIntent        // reliable: DB write recording the intent
	phWait          // command sent, waiting for the reply
	phSave          // DB write saving the result
	phMarkRec       // reliable: DB write moving the task to reconciliation
	phDown          // crashed, restarting
)

var phaseNames = [...]string{"idle", "recv", "lease", "intent", "wait", "save", "markrec", "down"}

type worker struct {
	idx   int
	inc   int // incarnation; bumps on crash so stale replies are ignored
	ph    phase
	since int
	until int
	m     *message
	u     *unacked
	t     *task
	cmd   *command
	tries int
}
