package notify

import (
	"context"
	"fmt"
)

// Outbox is a bounded in-memory queue. Messages stay queued until Gotify
// accepts them; when more than max pile up, the oldest are dropped and
// summarised in one message once delivery works again.
type Outbox struct {
	sender      Sender
	max         int
	summaryPrio int
	queue       []Message
	dropped     int
}

// NewOutbox creates an outbox holding at most max messages.
func NewOutbox(s Sender, max, summaryPriority int) *Outbox {
	if max < 1 {
		max = 1
	}
	return &Outbox{sender: s, max: max, summaryPrio: summaryPriority}
}

// Add queues a message, dropping the oldest on overflow.
func (o *Outbox) Add(m Message) {
	if len(o.queue) >= o.max {
		o.queue = o.queue[1:]
		o.dropped++
	}
	o.queue = append(o.queue, m)
}

// Len returns the number of queued messages (excluding the overflow summary).
func (o *Outbox) Len() int { return len(o.queue) }

// Dropped returns how many messages were dropped and are not yet summarised.
func (o *Outbox) Dropped() int { return o.dropped }

// Flush sends queued messages in order and stops at the first failure; the
// rest stays queued for the next cycle. It returns the number sent.
func (o *Outbox) Flush(ctx context.Context) (int, error) {
	sent := 0
	if o.dropped > 0 && len(o.queue) > 0 {
		sum := Message{
			Title:    "Mail-Archiver Watchdog: Meldungen verworfen",
			Body:     fmt.Sprintf("Gotify war nicht erreichbar. %d ältere Meldung(en) wurden verworfen, weil die Warteschlange (%d) voll war. Die folgenden Meldungen sind die neuesten.", o.dropped, o.max),
			Priority: o.summaryPrio,
		}
		if err := o.sender.Send(ctx, sum); err != nil {
			return sent, err
		}
		o.dropped = 0
	}
	for len(o.queue) > 0 {
		if err := o.sender.Send(ctx, o.queue[0]); err != nil {
			return sent, err
		}
		o.queue = o.queue[1:]
		sent++
	}
	return sent, nil
}
