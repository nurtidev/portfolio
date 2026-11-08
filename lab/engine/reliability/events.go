package reliability

// Event is one line of the journal. It is language-neutral: the page turns
// Kind + fields into a human sentence (RU/EN templates live in the page).
type Event struct {
	T     int    `json:"t"`              // tick
	Kind  string `json:"k"`              // see the ev* constants
	Level string `json:"l"`              // trace | info | warn | bad | good
	Task  string `json:"task,omitempty"` // task label, e.g. "1043" or "1043·2"
	W     int    `json:"w,omitempty"`    // worker number, 1-based
	N     int    `json:"n,omitempty"`    // kind-specific number
}

// Event levels.
const (
	lvTrace = "trace" // normal flow, hidden by default
	lvInfo  = "info"
	lvWarn  = "warn" // a fault happened
	lvBad   = "bad"  // a business-visible error: loss or duplicate
	lvGood  = "good" // a safeguard did its job
)

// Event kinds. Keep in sync with the templates in lab/reliability/i18n.js.
const (
	evAccepted      = "accepted"       // task created
	evDone          = "done"           // result saved
	evDedupAPI      = "dedup_api"      // repeat with the same key → existing task returned
	evNaiveDupTask  = "naive_dup_task" // repeat without a key → another task for the same operation
	evClientTimeout = "client_timeout" // client got no answer → resends (N = attempt)
	evClientRetry   = "client_retry"   // manual repeat by the client
	evClientGaveUp  = "client_gave_up"
	evPublishLost   = "publish_lost" // naive: broker down, error swallowed, task never sent
	evOutboxHold    = "outbox_hold"  // reliable: broker down, outbox keeps rows (N = rows)
	evOutboxDrain   = "outbox_drain" // reliable: broker back, outbox flushing (N = rows)
	evBrokerDown    = "broker_down"
	evBrokerUp      = "broker_up"
	evExtSlow       = "ext_slow"
	evExtNormal     = "ext_normal"
	evCrashBefore   = "crash_before_cmd"
	evCrashMid      = "crash_mid_send"
	evCrashAfter    = "crash_after_cmd"
	evCrashSave     = "crash_before_save"
	evWorkerUp      = "worker_up"
	evRedeliver     = "redeliver"    // broker redelivered: consumer gone or ack lost
	evDupDelivery   = "dup_delivery" // broker delivered a message twice
	evAckLost       = "ack_lost"     // broker down when the worker acked
	evSkipDone      = "skip_done"    // duplicate message for a finished task
	evSkipBusy      = "skip_busy"    // task leased by another worker (N = worker)
	evSkipRec       = "skip_rec"     // task is under reconciliation
	evLeaseRequeue  = "lease_requeue"
	evLeaseRec      = "lease_rec"
	evTimeoutRec    = "timeout_rec"
	evNaiveRetry    = "naive_retry" // N = attempt
	evNaiveGiveUp   = "naive_giveup"
	evLinkDrop      = "link_drop"
	evCmdLost       = "cmd_lost"
	evRecExecuted   = "rec_executed"
	evRecPending    = "rec_pending"
	evRecRequeue    = "rec_requeue"
	evDouble        = "double" // the external system executed an operation again (N = times)
	evLateReply     = "late_reply"
	evSpike         = "spike" // N = operations
)

// maxPendingEvents bounds the buffer between two Step calls.
const maxPendingEvents = 400

func (s *Sim) emit(kind, level string, t *task, w int, n int) {
	e := Event{T: s.now, Kind: kind, Level: level, W: w, N: n}
	if t != nil {
		e.Task = t.label()
	}
	if len(s.events) >= maxPendingEvents {
		// Drop the oldest trace event first; never drop faults or errors.
		for i := range s.events {
			if s.events[i].Level == lvTrace {
				s.events = append(s.events[:i], s.events[i+1:]...)
				break
			}
		}
		if len(s.events) >= maxPendingEvents {
			s.events = s.events[1:]
		}
	}
	s.events = append(s.events, e)
}

// TakeEvents returns the events since the previous call and clears the buffer.
func (s *Sim) TakeEvents() []Event {
	ev := s.events
	s.events = nil
	return ev
}
