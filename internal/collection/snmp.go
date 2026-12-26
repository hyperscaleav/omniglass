package collection

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The SNMP transport client (#814): a v2c scalar GET, and a table walk
// (#2853) by GETBULK to the end of each column's subtree. The getter is a
// capability wrapper like the pingers and probers: an interface the runner
// consumes, a real implementation over the wire, and the real implementation
// proven by an integration test against an actual agent.

// SignalSNMPResponseTime is the snmp request rung's timing, one observation
// per answered probe (decision 7a of #1076; folded into rtt by #1063).
const SignalSNMPResponseTime = probekeys.SNMPResponseTime

// defaultSNMPTimeout bounds a get, or a whole walk, when the task sets none.
const defaultSNMPTimeout = 5 * time.Second

// SNMPGetter runs one v2c scalar GET and returns the response values keyed by
// OID, every value rendered as a string (the interpreter types them by lane).
// Any response is an answer, a noSuchObject included; an authorizationError
// is a TerminalError of class auth; a wrong community, which v2c drops
// silently, is a timeout.
type SNMPGetter interface {
	Get(ctx context.Context, target, community string, oids []string, timeout time.Duration) (map[string]string, error)
}

// SNMPWalker reads a table's columns (#2853): each by GETBULK from its OID to
// the end of its subtree, the whole walk bounded by the timeout and each
// column by the walk's row cap.
type SNMPWalker interface {
	Walk(ctx context.Context, target, community string, w driver.Walk, timeout time.Duration) (*driver.Walked, error)
}

// SNMPClient is the real client: a getter and a walker over one wire.
type SNMPClient interface {
	SNMPGetter
	SNMPWalker
}

// NewSNMPGetter returns the real gosnmp-backed client.
func NewSNMPGetter(opts ...DialOption) SNMPClient { return &snmpGetter{guard: guardOf(opts)} }

// NewTalliedSNMPGetter is the real client counting each datagram it sends on
// the outpost's tally (#1639).
func NewTalliedSNMPGetter(tally *RequestTally, opts ...DialOption) SNMPClient {
	return &snmpGetter{tally: tally, guard: guardOf(opts)}
}

type snmpGetter struct {
	tally *RequestTally
	guard *Guard
}

// snmpCount counts one client's datagrams on the tally: each send is a
// request, and a send that follows an open one (a library retry) means the
// open one drew no answer in time. The hooks run on the client's goroutine.
type snmpCount struct {
	tally *RequestTally
	tok   TallyToken
	open  bool
}

func (c *snmpCount) hook(client *gosnmp.GoSNMP) {
	if c.tally == nil {
		return
	}
	client.OnSent = func(*gosnmp.GoSNMP) {
		if c.open {
			c.tok.End(TallyTimedOut)
		}
		c.tok, c.open = c.tally.Begin(TallySNMP), true
	}
}

// settle ends the open request by how its exchange came back.
func (c *snmpCount) settle(res *gosnmp.SnmpPacket, err error) {
	if !c.open {
		return
	}
	switch {
	case err != nil:
		c.tok.End(errOutcome(err))
	case res.Error == gosnmp.AuthorizationError:
		c.tok.End(TallyRefused)
	default:
		c.tok.End(TallyAnswered)
	}
	c.open = false
}

// dial readies a v2c client for target, its request timeout timeout and its
// datagrams on the tally.
func (g *snmpGetter) dial(ctx context.Context, target, community string, timeout time.Duration) (*gosnmp.GoSNMP, *snmpCount, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		// A bare host polls the well-known port, mirroring how the probes
		// treat a portless target.
		host, portStr = target, "161"
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, nil, fmt.Errorf("collection: snmp target %q: bad port: %w", target, err)
	}
	client := &gosnmp.GoSNMP{
		Target:    host,
		Port:      uint16(port),
		Community: community,
		Version:   gosnmp.Version2c,
		Timeout:   timeout,
		Retries:   0,
		Context:   ctx,
		Control:   g.guard.controlFor(target),
	}
	count := &snmpCount{tally: g.tally}
	count.hook(client)
	if err := client.Connect(); err != nil {
		return nil, nil, fmt.Errorf("collection: snmp connect %s: %w", target, err)
	}
	return client, count, nil
}

// errAuthorization is an agent's authorizationError (#821): it knows the
// community and its access policy refuses it, a refusal retrying cannot fix,
// where a wrong community is dropped silently and reads as a timeout. A new
// error each time, since a TerminalError's holder may rewrite its reason.
func errAuthorization() error {
	return &TerminalError{Class: driver.ClassAuth, Reason: "the agent answered authorizationError for the community"}
}

func (g *snmpGetter) Get(ctx context.Context, target, community string, oids []string, timeout time.Duration) (map[string]string, error) {
	if timeout <= 0 {
		timeout = defaultSNMPTimeout
	}
	client, count, err := g.dial(ctx, target, community, timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Conn.Close() }()

	res, err := client.Get(oids)
	count.settle(res, err)
	if err != nil {
		return nil, fmt.Errorf("collection: snmp get %s: %w", target, err)
	}
	if res.Error == gosnmp.AuthorizationError {
		return nil, errAuthorization()
	}
	out := make(map[string]string, len(res.Variables))
	for _, v := range res.Variables {
		s, ok := renderSNMPValue(v)
		if !ok {
			// noSuchObject / noSuchInstance / a type the menu cannot carry:
			// leave it out, and the interpreter's locate step faults it by
			// name rather than shipping a placeholder.
			continue
		}
		out[strings.TrimPrefix(v.Name, ".")] = s
	}
	return out, nil
}

// Walk reads each of the walk's columns by GETBULK from the column's OID
// until an answer leaves its subtree (or the agent's view ends), so a column
// with no rows is a complete read of none. The whole walk shares one budget,
// the timeout; a walk that runs past it, or that the agent refuses or errors
// on, is a fault naming the column and lands nothing, never an empty table.
// A column holding more rows than the cap stops at it: the walk returns the
// rows read and says which cap it met (Walked.Capped).
func (g *snmpGetter) Walk(ctx context.Context, target, community string, w driver.Walk, timeout time.Duration) (*driver.Walked, error) {
	if timeout <= 0 {
		timeout = defaultSNMPTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, count, err := g.dial(ctx, target, community, timeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Conn.Close() }()

	out := &driver.Walked{Columns: map[string]map[string]string{}}
	limit, reps := w.MaxRowsOr(), uint32(w.RepetitionsOr())
	read := 0
	for _, col := range w.ColumnOIDs() {
		cells := map[string]string{}
		out.Columns[col] = cells
		capped, err := walkColumn(client, count, col, reps, limit, cells)
		read += len(cells)
		if err != nil {
			if ctx.Err() != nil || errOutcome(err) == TallyTimedOut {
				return nil, fmt.Errorf("collection: snmp walk of %s on %s timed out after %s, %d rows read: %w", col, target, timeout, read, err)
			}
			if _, ok := AsTerminal(err); ok {
				return nil, err
			}
			return nil, fmt.Errorf("collection: snmp walk of %s on %s: %w", col, target, err)
		}
		if capped && out.Capped == 0 {
			out.Capped, out.CappedColumn = limit, col
		}
	}
	return out, nil
}

// walkColumn reads one column's rows into cells, by row index, until an
// answer leaves the column's subtree; capped reports a column with more rows
// than limit, of which the first limit were read. A cell whose type the
// interpreter cannot carry is left out, as a get leaves it out, so an emit
// reading it faults on its row.
func walkColumn(client *gosnmp.GoSNMP, count *snmpCount, col string, reps uint32, limit int, cells map[string]string) (capped bool, err error) {
	prefix := col + "."
	from := col
	rows := 0
	for {
		res, err := client.GetBulk([]string{from}, 0, reps)
		count.settle(res, err)
		if err != nil {
			return false, err
		}
		switch res.Error {
		case gosnmp.NoError:
		case gosnmp.AuthorizationError:
			return false, errAuthorization()
		default:
			return false, fmt.Errorf("the agent answered %s", res.Error)
		}
		if len(res.Variables) == 0 {
			return false, nil
		}
		for _, v := range res.Variables {
			name := strings.TrimPrefix(v.Name, ".")
			if v.Type == gosnmp.EndOfMibView || v.Type == gosnmp.NoSuchObject || v.Type == gosnmp.NoSuchInstance || !strings.HasPrefix(name, prefix) {
				return false, nil
			}
			if driver.CompareOIDs(name, from) <= 0 {
				// An agent answering out of order would walk forever.
				return false, fmt.Errorf("the agent answered %s after %s, out of order", name, from)
			}
			from = name
			if rows == limit {
				return true, nil
			}
			rows++
			if s, ok := renderSNMPValue(v); ok {
				cells[strings.TrimPrefix(name, prefix)] = s
			}
		}
	}
}

// renderSNMPValue stringifies one varbind: octet strings as text, the numeric
// families in decimal. ok is false for the exception markers and types the
// interpreter has no lane story for.
func renderSNMPValue(v gosnmp.SnmpPDU) (string, bool) {
	switch v.Type {
	case gosnmp.OctetString:
		b, ok := v.Value.([]byte)
		if !ok {
			return "", false
		}
		return string(b), true
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Gauge32, gosnmp.TimeTicks, gosnmp.Counter64, gosnmp.Uinteger32:
		return fmt.Sprintf("%d", gosnmp.ToBigInt(v.Value)), true
	case gosnmp.ObjectIdentifier:
		s, ok := v.Value.(string)
		return s, ok
	case gosnmp.IPAddress:
		s, ok := v.Value.(string)
		return s, ok
	default:
		return "", false
	}
}
