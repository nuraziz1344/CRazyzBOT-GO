package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubQueryCall struct {
	query string
	args  []driver.Value
}

type stubQueryResponse struct {
	columns []string
	rows    [][]driver.Value
	err     error
}

type stubExecResponse struct {
	rowsAffected int64
	err          error
}

type stubDBState struct {
	mu           sync.Mutex
	calls        []stubQueryCall
	queryHandler func(query string, args []driver.Value) (stubQueryResponse, bool)
	execHandler  func(query string, args []driver.Value) (stubExecResponse, bool)
	committed    int
	rolledBack   int
}

func (s *stubDBState) record(query string, args []driver.NamedValue) []driver.Value {
	vals := make([]driver.Value, len(args))
	for i, a := range args {
		vals[i] = a.Value
	}
	s.mu.Lock()
	s.calls = append(s.calls, stubQueryCall{query: query, args: vals})
	s.mu.Unlock()
	return vals
}

type stubDriver struct{}

var (
	stubRegistryMu sync.Mutex
	stubStates     = map[string]*stubDBState{}
	stubSeq        int
)

func init() {
	sql.Register("sticker_stub", &stubDriver{})
}

func newStubStore(t *testing.T, state *stubDBState) *PostgresSubscriptionStore {
	t.Helper()
	stubRegistryMu.Lock()
	stubSeq++
	dsn := fmt.Sprintf("stub-%d", stubSeq)
	stubStates[dsn] = state
	stubRegistryMu.Unlock()

	t.Cleanup(func() {
		stubRegistryMu.Lock()
		delete(stubStates, dsn)
		stubRegistryMu.Unlock()
	})

	db, err := sql.Open("sticker_stub", dsn)
	if err != nil {
		t.Fatalf("open stub db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &PostgresSubscriptionStore{db: db}
}

func (d *stubDriver) Open(name string) (driver.Conn, error) {
	stubRegistryMu.Lock()
	state := stubStates[name]
	stubRegistryMu.Unlock()
	if state == nil {
		return nil, fmt.Errorf("unknown stub dsn %q", name)
	}
	return &stubConn{state: state}, nil
}

type stubConn struct {
	state *stubDBState
}

func (c *stubConn) Prepare(query string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubConn) Close() error                              { return nil }
func (c *stubConn) Begin() (driver.Tx, error)                 { return &stubTx{state: c.state}, nil }
func (c *stubConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return &stubTx{state: c.state}, nil
}

func (c *stubConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	vals := c.state.record(query, args)
	if c.state.execHandler != nil {
		if resp, ok := c.state.execHandler(query, vals); ok {
			if resp.err != nil {
				return nil, resp.err
			}
			return driver.RowsAffected(resp.rowsAffected), nil
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *stubConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	vals := c.state.record(query, args)
	if c.state.queryHandler != nil {
		if resp, ok := c.state.queryHandler(query, vals); ok {
			if resp.err != nil {
				return nil, resp.err
			}
			return &stubRows{columns: resp.columns, rows: resp.rows}, nil
		}
	}
	return &stubRows{}, nil
}

type stubTx struct {
	state *stubDBState
}

func (t *stubTx) Commit() error {
	t.state.mu.Lock()
	t.state.committed++
	t.state.mu.Unlock()
	return nil
}

func (t *stubTx) Rollback() error {
	t.state.mu.Lock()
	t.state.rolledBack++
	t.state.mu.Unlock()
	return nil
}

type stubRows struct {
	columns []string
	rows    [][]driver.Value
	idx     int
}

func (r *stubRows) Columns() []string { return r.columns }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

var stickerTestCols = []string{
	"id", "file_hash", "content_hash", "source", "is_animated", "has_audio", "audio_seconds",
	"webp_path", "audio_path", "thumb_path", "usage_count", "unique_senders",
	"published", "created_at", "published_at",
}

func stickerRowValues(id int64, fileHash, contentHash, source string, animated, audio bool, secs float64, usage, unique int, published bool) []driver.Value {
	now := time.Unix(1700000000, 0).UTC()
	var pubAt driver.Value
	if published {
		pubAt = now
	}
	return []driver.Value{
		id, fileHash, contentHash, source, animated, audio, secs,
		"data/stickers/" + fileHash[:2] + "/" + fileHash + ".webp",
		"",
		"data/stickers/" + fileHash[:2] + "/" + fileHash + ".thumb.png",
		int64(usage), int64(unique), published, now, pubAt,
	}
}

func TestCreateTablesIncludesStickers(t *testing.T) {
	state := &stubDBState{}
	store := newStubStore(t, state)

	if err := createTables(context.Background(), store.db); err != nil {
		t.Fatalf("createTables failed: %v", err)
	}

	var sawStickers, sawSenders, sawPopularIdx, sawContentIdx bool
	for _, call := range state.calls {
		switch {
		case strings.Contains(call.query, "CREATE TABLE IF NOT EXISTS stickers"):
			sawStickers = true
		case strings.Contains(call.query, "CREATE TABLE IF NOT EXISTS sticker_senders"):
			sawSenders = true
		case strings.Contains(call.query, "idx_stickers_published_source_popular"):
			sawPopularIdx = true
		case strings.Contains(call.query, "idx_stickers_content_hash"):
			sawContentIdx = true
		}
	}
	if !sawStickers || !sawSenders || !sawPopularIdx || !sawContentIdx {
		t.Fatalf("missing expected sticker DDL statements: stickers=%v senders=%v popularIdx=%v contentIdx=%v",
			sawStickers, sawSenders, sawPopularIdx, sawContentIdx)
	}
}

func TestRecordStickerSeen(t *testing.T) {
	state := &stubDBState{
		execHandler: func(query string, args []driver.Value) (stubExecResponse, bool) {
			if strings.Contains(query, "INSERT INTO sticker_senders") {
				return stubExecResponse{rowsAffected: 1}, true
			}
			return stubExecResponse{rowsAffected: 1}, true
		},
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			if strings.Contains(query, "UPDATE stickers") && strings.Contains(query, "RETURNING id, published, unique_senders, usage_count") {
				if got := args[1]; got != int64(1) {
					t.Errorf("expected senderDelta=1, got %v", got)
				}
				return stubQueryResponse{
					columns: []string{"id", "published", "unique_senders", "usage_count"},
					rows:    [][]driver.Value{{int64(42), false, int64(3), int64(5)}},
				}, true
			}
			return stubQueryResponse{}, false
		},
	}
	store := newStubStore(t, state)

	res, err := store.RecordStickerSeen(context.Background(), "abcdef01", "user1@s.whatsapp.net")
	if err != nil {
		t.Fatalf("RecordStickerSeen failed: %v", err)
	}
	if res.ID != 42 || res.Published || res.UniqueSenders != 3 || res.UsageCount != 5 {
		t.Fatalf("unexpected StickerSeenResult: %+v", res)
	}
	if state.committed != 1 {
		t.Fatalf("expected 1 commit, got %d", state.committed)
	}
}

func TestRecordStickerSeenEmptySenderSkipsSenderInsert(t *testing.T) {
	state := &stubDBState{
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			if strings.Contains(query, "UPDATE stickers") {
				if got := args[1]; got != int64(0) {
					t.Errorf("expected senderDelta=0 for empty sender, got %v", got)
				}
				return stubQueryResponse{
					columns: []string{"id", "published", "unique_senders", "usage_count"},
					rows:    [][]driver.Value{{int64(7), true, int64(2), int64(4)}},
				}, true
			}
			return stubQueryResponse{}, false
		},
	}
	store := newStubStore(t, state)

	res, err := store.RecordStickerSeen(context.Background(), "abcdef01", "")
	if err != nil {
		t.Fatalf("RecordStickerSeen failed: %v", err)
	}
	if res.ID != 7 || !res.Published || res.UniqueSenders != 2 || res.UsageCount != 4 {
		t.Fatalf("unexpected StickerSeenResult: %+v", res)
	}
	for _, call := range state.calls {
		if strings.Contains(call.query, "INSERT INTO sticker_senders") {
			t.Fatalf("did not expect sticker_senders insert for empty sender")
		}
	}
}

func TestPublishStickerBotDeduplicatesByContentHash(t *testing.T) {
	state := &stubDBState{
		execHandler: func(query string, args []driver.Value) (stubExecResponse, bool) {
			if strings.Contains(query, "INSERT INTO sticker_senders") {
				if args[0] != "existinghash" {
					t.Errorf("expected sender recorded against existing file_hash, got %v", args[0])
				}
				return stubExecResponse{rowsAffected: 1}, true
			}
			return stubExecResponse{rowsAffected: 1}, true
		},
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			if strings.Contains(query, "WHERE published = TRUE AND content_hash = $1") {
				return stubQueryResponse{
					columns: stickerTestCols,
					rows: [][]driver.Value{
						stickerRowValues(11, "existinghash", "samecontent", StickerSourceBot, false, false, 0, 1, 1, true),
					},
				}, true
			}
			if strings.Contains(query, "UPDATE stickers") && strings.Contains(query, "WHERE id = $1") {
				return stubQueryResponse{
					columns: stickerTestCols,
					rows: [][]driver.Value{
						stickerRowValues(11, "existinghash", "samecontent", StickerSourceBot, false, false, 0, 2, 2, true),
					},
				}, true
			}
			return stubQueryResponse{}, false
		},
	}
	store := newStubStore(t, state)

	rec, err := store.PublishSticker(context.Background(), &StickerRecord{
		FileHash:    "newhash",
		ContentHash: "samecontent",
		Source:      StickerSourceBot,
	}, "user2@s.whatsapp.net")
	if err != nil {
		t.Fatalf("PublishSticker failed: %v", err)
	}
	if rec.ID != 11 || rec.FileHash != "existinghash" || rec.UsageCount != 2 || rec.UniqueSenders != 2 {
		t.Fatalf("unexpected deduplicated record: %+v", rec)
	}
}

func TestGetPublishedStickerByIDNotFound(t *testing.T) {
	state := &stubDBState{
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			return stubQueryResponse{columns: stickerTestCols, rows: nil}, true
		},
	}
	store := newStubStore(t, state)

	_, err := store.GetPublishedStickerByID(context.Background(), 999)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows, got %v", err)
	}
}

func TestListPopularAndBotStickers(t *testing.T) {
	state := &stubDBState{
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			if strings.Contains(query, "SELECT COUNT(*)") {
				return stubQueryResponse{
					columns: []string{"count"},
					rows:    [][]driver.Value{{int64(2)}},
				}, true
			}
			if strings.Contains(query, "FROM stickers") {
				src, _ := args[0].(string)
				return stubQueryResponse{
					columns: stickerTestCols,
					rows: [][]driver.Value{
						stickerRowValues(10, "aabbcc", "cc1", src, false, false, 0, 5, 3, true),
						stickerRowValues(9, "ddeeff", "cc2", src, true, false, 0, 4, 3, true),
					},
				}, true
			}
			return stubQueryResponse{}, false
		},
	}
	store := newStubStore(t, state)

	pop, total, err := store.ListPopularStickers(context.Background(), 10, 0)
	if err != nil {
		t.Fatalf("ListPopularStickers failed: %v", err)
	}
	if total != 2 || len(pop) != 2 || pop[0].Source != StickerSourceReceived {
		t.Fatalf("unexpected popular result: total=%d items=%+v", total, pop)
	}

	bot, total, err := store.ListBotStickers(context.Background(), 10, 0)
	if err != nil {
		t.Fatalf("ListBotStickers failed: %v", err)
	}
	if total != 2 || len(bot) != 2 || bot[0].Source != StickerSourceBot {
		t.Fatalf("unexpected bot result: total=%d items=%+v", total, bot)
	}
}

func TestGetRandomPublishedStickerFilter(t *testing.T) {
	var capturedQuery string
	var capturedArgs []driver.Value
	state := &stubDBState{
		queryHandler: func(query string, args []driver.Value) (stubQueryResponse, bool) {
			capturedQuery = query
			capturedArgs = args
			return stubQueryResponse{
				columns: stickerTestCols,
				rows: [][]driver.Value{
					stickerRowValues(5, "112233", "445566", StickerSourceBot, true, true, 2.5, 1, 1, true),
				},
			}, true
		},
	}
	store := newStubStore(t, state)

	rec, err := store.GetRandomPublishedSticker(context.Background(), StickerFilter{
		Source:       StickerSourceBot,
		OnlyAnimated: true,
		OnlyAudio:    true,
	})
	if err != nil {
		t.Fatalf("GetRandomPublishedSticker failed: %v", err)
	}
	if rec.ID != 5 || !rec.IsAnimated || !rec.HasAudio {
		t.Fatalf("unexpected random sticker: %+v", rec)
	}
	if !strings.Contains(capturedQuery, "source = $1") ||
		!strings.Contains(capturedQuery, "is_animated = TRUE") ||
		!strings.Contains(capturedQuery, "has_audio = TRUE") ||
		!strings.Contains(capturedQuery, "ORDER BY RANDOM()") {
		t.Fatalf("unexpected random query: %s", capturedQuery)
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != StickerSourceBot {
		t.Fatalf("unexpected random query args: %v", capturedArgs)
	}
}
