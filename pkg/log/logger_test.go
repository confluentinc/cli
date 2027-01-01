package log

import (
	"bytes"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLogger_Flush(t *testing.T) {
	tests := []struct {
		name     string
		level    Level
		wantEmit bool
	}{
		{
			name:     "emit message that should be emitted",
			level:    TRACE,
			wantEmit: true,
		},
		{
			name:     "buffer messages that shouldn't be emitted",
			level:    ERROR,
			wantEmit: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			buf := new(bytes.Buffer)
			l := New(test.level, buf)
			l.Debug("hi there")
			if test.wantEmit {
				require.Len(t, l.buffer, 0)
			} else {
				require.Len(t, l.buffer, 1)
			}
			l.Flush()
			require.Len(t, l.buffer, 0)
			if test.wantEmit {
				require.Contains(t, buf.String(), "hi there")
			} else {
				require.Empty(t, buf.String())
			}
		})
	}
}

// A message another goroutine appends while Flush is emitting belongs to the next
// Flush, not to the bin.
type appendOnWrite struct {
	l    *Logger
	done bool
}

func (w *appendOnWrite) Write(p []byte) (int, error) {
	if !w.done {
		w.done = true
		w.l.append(DEBUG, "late message")
	}
	return len(p), nil
}

func TestLogger_FlushKeepsMessagesAppendedWhileEmitting(t *testing.T) {
	w := &appendOnWrite{}
	l := New(DEBUG, w)
	w.l = l
	l.append(DEBUG, "first message")

	l.Flush()

	require.Len(t, l.buffer, 1)
	require.Equal(t, "late message", l.buffer[0].message)
}

// Background goroutines (e.g. a drain that wait.Call has abandoned) log while the
// main goroutine logs and flushes. Run with -race: an unguarded buffer fails here.
func TestLogger_ConcurrentAppendAndFlush(t *testing.T) {
	const writers, perWriter = 8, 200

	// At ERROR a debug message is buffered rather than emitted.
	l := New(ERROR, new(bytes.Buffer))

	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWriter {
				l.Debug("msg")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range perWriter {
			l.Flush()
		}
	}()
	wg.Wait()

	l.Flush()
	l.bufferMu.Lock()
	defer l.bufferMu.Unlock()
	require.Empty(t, l.buffer)
}
