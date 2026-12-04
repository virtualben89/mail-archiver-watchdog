package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

// maxSummaryTitles bounds how many evicted titles the overflow summary lists.
const maxSummaryTitles = 30

// Outbox is a bounded in-memory queue. Messages stay queued until Gotify
// accepts them. When more than max pile up, the oldest are dropped and
// summarised (with their titles) in one message before the next delivery.
// A message that Gotify rejects permanently (see PermanentError) is dropped
// instead of blocking everything behind it.
type Outbox struct {
	sender      Sender
	max         int
	summaryPrio int
	queue       []Message
	dropped     int
	droppedHead []string // titles of the first dropped messages, at most maxSummaryTitles
	rejected    int

	// OnReject, if set, is called for every permanently rejected message.
	OnReject func(m Message, err error)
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
		if len(o.droppedHead) < maxSummaryTitles {
			o.droppedHead = append(o.droppedHead, o.queue[0].Title)
		}
		o.queue = o.queue[1:]
		o.dropped++
	}
	o.queue = append(o.queue, m)
}

// Len returns the number of queued messages (excluding the overflow summary).
func (o *Outbox) Len() int { return len(o.queue) }

// Dropped returns how many messages were dropped and are not yet summarised.
func (o *Outbox) Dropped() int { return o.dropped }

// Rejected returns how many messages Gotify rejected permanently so far.
func (o *Outbox) Rejected() int { return o.rejected }

func (o *Outbox) summary() Message {
	var b strings.Builder
	fmt.Fprintf(&b, "%d ältere Meldung(en) wurden verworfen, weil die Warteschlange (%d) voll war.", o.dropped, o.max)
	if len(o.droppedHead) > 0 {
		b.WriteString("\n\nBetroffen:\n\n")
		for _, t := range o.droppedHead {
			fmt.Fprintf(&b, "- %s\n", textutil.Text(t, textutil.MaxName))
		}
		if more := o.dropped - len(o.droppedHead); more > 0 {
			fmt.Fprintf(&b, "- … und %d weitere\n", more)
		}
	}
	b.WriteString("\nDie folgenden Meldungen sind die neuesten.")
	return Message{
		Title:    "Mail-Archiver Watchdog: Meldungen verworfen",
		Body:     textutil.TruncateBytes(b.String(), textutil.MaxBody),
		Priority: o.summaryPrio,
	}
}

// deliver sends m. A permanent rejection drops the message (ok=false, no
// error); a transient failure is returned and keeps the message queued.
func (o *Outbox) deliver(ctx context.Context, m Message) (sent bool, err error) {
	err = o.sender.Send(ctx, m)
	if err == nil {
		return true, nil
	}
	var pe *PermanentError
	if errors.As(err, &pe) {
		o.rejected++
		if o.OnReject != nil {
			o.OnReject(m, err)
		}
		return false, nil
	}
	return false, err
}

// Flush sends queued messages in order. A transient failure stops the flush
// and the rest stays queued for the next cycle; a permanently rejected message
// is dropped and the flush continues. It returns the number sent.
func (o *Outbox) Flush(ctx context.Context) (int, error) {
	sent := 0
	if o.dropped > 0 && len(o.queue) > 0 {
		ok, err := o.deliver(ctx, o.summary())
		if err != nil {
			return sent, err
		}
		if ok {
			sent++
		}
		o.dropped, o.droppedHead = 0, nil
	}
	for len(o.queue) > 0 {
		ok, err := o.deliver(ctx, o.queue[0])
		if err != nil {
			return sent, err
		}
		o.queue = o.queue[1:]
		if ok {
			sent++
		}
	}
	return sent, nil
}
