package store

// Worker processes for the gate, and the synthetic data they write. The test program starts itself again
// as a worker, so that a kill ends a real process with its own locks and memory.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const workerVariable = "KNOTEN_STORE_TEST_WORKER"

func TestMain(m *testing.M) {
	if os.Getenv(workerVariable) == "" {
		os.Exit(m.Run())
	}
	if err := runWorker(os.Args[1:]); err != nil {
		fmt.Println("result", err)
		os.Exit(1)
	}
}

// Each operation is one transaction. It adds membersPerOperation rows to the history, replaces the same number
// of rows in "current" and adds one to a counter. A half-applied, lost or overlapping write breaks one of these.
const (
	membersPerOperation = 5

	gateSchema = `
		CREATE TABLE history (
			writer TEXT, operation INTEGER, member INTEGER, content BLOB NOT NULL,
			PRIMARY KEY (writer, operation, member)
		) STRICT;
		CREATE TABLE current (
			member INTEGER PRIMARY KEY, writer TEXT NOT NULL, operation INTEGER NOT NULL, content BLOB NOT NULL
		) STRICT;
		CREATE TABLE counter (value INTEGER NOT NULL) STRICT;
		INSERT INTO counter VALUES (0);`
)

// expectedContent derives a value from its identity, so that a reader can verify it without asking the writer.
func expectedContent(writer string, operation, member int) []byte {
	seed := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%d", writer, operation, member))
	size := 100 + int(seed[0])*16 // Up to 4,180 bytes, so that some values need more than one page.
	return slices.Repeat(seed[:], size/len(seed)+1)[:size]
}

func writeOperation(ctx context.Context, target *Store, writer string, operation int) error {
	return target.Write(ctx, func(transaction *sql.Tx) error {
		var counter int
		if err := transaction.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&counter); err != nil {
			return err
		}
		if _, err := transaction.ExecContext(ctx, `UPDATE counter SET value = ?`, counter+1); err != nil {
			return err
		}
		for member := range membersPerOperation {
			content := expectedContent(writer, operation, member)
			if _, err := transaction.ExecContext(ctx, `INSERT INTO history VALUES (?, ?, ?, ?)`,
				writer, operation, member, content); err != nil {
				return err
			}
			if _, err := transaction.ExecContext(ctx, `INSERT OR REPLACE INTO current VALUES (?, ?, ?, ?)`,
				member, writer, operation, content); err != nil {
				return err
			}
		}
		return nil
	})
}

type identity struct {
	writer            string
	operation, member int
}

// readVerified runs a query for writer, operation, member and content, and compares each content with its identity.
func readVerified(ctx context.Context, transaction *sql.Tx, query string, arguments ...any) ([]identity, error) {
	rows, err := transaction.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []identity
	for rows.Next() {
		var row identity
		var content []byte
		if err := rows.Scan(&row.writer, &row.operation, &row.member, &content); err != nil {
			return nil, err
		}
		if string(content) != string(expectedContent(row.writer, row.operation, row.member)) {
			return nil, fmt.Errorf("wrong content for %+v", row)
		}
		found = append(found, row)
	}
	return found, rows.Err()
}

// readCurrent verifies the rows that every operation replaces: all must come from the same operation.
func readCurrent(ctx context.Context, transaction *sql.Tx) (identity, error) {
	rows, err := readVerified(ctx, transaction, `SELECT writer, operation, member, content FROM current`)
	if err != nil {
		return identity{}, err
	}
	if len(rows) != membersPerOperation {
		return identity{}, fmt.Errorf("%d current rows, want %d", len(rows), membersPerOperation)
	}
	for _, row := range rows {
		if row.writer != rows[0].writer || row.operation != rows[0].operation {
			return identity{}, fmt.Errorf("half-applied operation: %+v beside %+v", row, rows[0])
		}
	}
	return rows[0], nil
}

// verifyHistory checks every stored value and returns the number of operations of each writer.
func verifyHistory(ctx context.Context, source *Store) (map[string]int, error) {
	saved := map[string]int{}
	err := source.Read(ctx, func(transaction *sql.Tx) error {
		rows, err := readVerified(ctx, transaction,
			`SELECT writer, operation, member, content FROM history ORDER BY writer, operation, member`)
		if err != nil {
			return err
		}
		for position, row := range rows {
			if member := position % membersPerOperation; row.member != member {
				return fmt.Errorf("half-applied operation: %+v where member %d belongs", row, member)
			}
			if row.member == 0 {
				saved[row.writer]++
			}
			if row.operation != saved[row.writer] {
				return fmt.Errorf("lost operation: found %+v, want operation %d", row, saved[row.writer])
			}
		}
		if len(rows)%membersPerOperation != 0 {
			return errors.New("half-applied operation at the end of the history")
		}
		if _, err := readCurrent(ctx, transaction); err != nil {
			return err
		}
		var counter int
		if err := transaction.QueryRowContext(ctx, `SELECT value FROM counter`).Scan(&counter); err != nil {
			return err
		}
		if counter != sum(saved) {
			return fmt.Errorf("the counter is %d after %d operations", counter, sum(saved))
		}
		return nil
	})
	return saved, err
}

// text is the key as a worker receives it, empty without a key.
func (k Key) text() string {
	if k.IsZero() {
		return ""
	}
	return k.hex()
}

func runWorker(arguments []string) error {
	ctx := context.Background()
	key, err := KeyFromEnvironment()
	if err != nil {
		return unwrapped(err)
	}
	switch arguments[0] {
	case "create":
		return createUntilKilled(ctx, arguments[1], key)
	case "migrate slowly":
		return migrateSlowly(ctx, arguments[1], key)
	case "restore":
		return restoreSlowly(ctx, arguments[1], arguments[2], key)
	}
	opened, err := Open(ctx, arguments[1], key)
	if err != nil {
		return unwrapped(err)
	}
	switch arguments[0] {
	case "open":
		fmt.Println("result opened")
	case "write":
		return writeUntilKilled(ctx, opened, arguments[2], arguments[3])
	case "serve":
		return serve(ctx, opened)
	case "back up":
		return backUpUntilKilled(ctx, opened)
	case "migrate":
		return reportAndWait(func() error { return migrate(ctx, opened.database, interruptedMigrations()) })
	case "release":
		return reportAndWait(func() error { return opened.ReleaseFreeSpace(ctx) })
	}
	return opened.Close()
}

// unwrapped reduces an error to the exported one it carries, which the parent process can compare.
func unwrapped(err error) error {
	for _, known := range []error{ErrWrongKey, ErrKeyNeeded, ErrMalformedKey} {
		if errors.Is(err, known) {
			return known
		}
	}
	return err
}

// writeUntilKilled reports an operation as confirmed only after its transaction is saved.
func writeUntilKilled(ctx context.Context, target *Store, writer, autocheckpoint string) error {
	target.database.SetMaxOpenConns(1) // The next setting belongs to one connection.
	if autocheckpoint != "0" {
		if _, err := target.database.ExecContext(ctx, `PRAGMA wal_autocheckpoint=`+autocheckpoint); err != nil {
			return err
		}
	}
	// The writer slows down instead of failing, so a slow computer only makes the test longer. In the 30 minutes
	// that a test may take, it adds at most 18,000 operations to the first 5,000: about 300 MB.
	const fastOperations = 5_000
	pause := time.Millisecond
	for operation := 1; ; operation++ {
		if _, err := fmt.Println("begin", writer, operation); err != nil {
			return err // The test is gone.
		}
		if err := writeOperation(ctx, target, writer, operation); err != nil {
			return err
		}
		fmt.Println("confirmed", writer, operation)
		if operation > fastOperations {
			pause = 100 * time.Millisecond
		}
		time.Sleep(pause)
	}
}

// serve reads and writes from several goroutines until its input closes, and stops at the first error.
func serve(ctx context.Context, target *Store) error {
	running, stop := context.WithCancel(ctx)
	go func() {
		io.Copy(io.Discard, os.Stdin)
		stop()
	}()
	var verifiedValues, reads atomic.Int64
	var failure error
	var failOnce sync.Once
	var tasks sync.WaitGroup
	repeat := func(pause time.Duration, step func(turn int) error) {
		tasks.Go(func() {
			for turn := 1; running.Err() == nil; turn++ {
				if err := step(turn); err != nil {
					failOnce.Do(func() { failure = err })
					stop()
				}
				time.Sleep(pause)
			}
		})
	}
	for _, writer := range []string{"server-a", "server-b"} {
		repeat(3*time.Millisecond, func(operation int) error {
			if err := writeOperation(ctx, target, writer, operation); err != nil {
				return fmt.Errorf("write: %w", err)
			}
			fmt.Println("confirmed", writer, operation)
			return nil
		})
	}
	for range 2 {
		repeat(time.Millisecond, func(int) error {
			return target.Read(ctx, func(transaction *sql.Tx) error {
				latest, err := readCurrent(ctx, transaction)
				if err != nil {
					return fmt.Errorf("read: %w", err)
				}
				// Older rows are read too, from pages that checkpoints and other processes moved.
				rows, err := readVerified(ctx, transaction, `SELECT writer, operation, member, content FROM history
					WHERE rowid IN (SELECT abs(random()) % (SELECT max(rowid) FROM history) + 1 FROM history LIMIT 20)
						OR (writer = ? AND operation = ?)`, latest.writer, latest.operation)
				if err != nil {
					return fmt.Errorf("read: %w", err)
				}
				reads.Add(1)
				verifiedValues.Add(int64(len(rows) + membersPerOperation))
				return nil
			})
		})
	}
	tasks.Wait()
	if failure != nil {
		return failure
	}
	fmt.Printf("result %d reads, %d values verified, 0 errors\n", reads.Load(), verifiedValues.Load())
	return target.Close()
}

// worker is a running worker process, seen from the test.
type worker struct {
	t       *testing.T
	command *exec.Cmd
	input   io.Closer
	done    chan struct{}

	mutex            sync.Mutex
	startedCount     int
	confirmedNumbers map[string]int
	result           string
}

func startWorker(t *testing.T, role, path, key string, arguments ...string) *worker {
	t.Helper()
	command := exec.Command(os.Args[0], append([]string{role, path}, arguments...)...)
	command.Env = append(os.Environ(), workerVariable+"=1", KeyVariable+"="+key)
	command.Stderr = os.Stderr
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	started := &worker{t: t, command: command, input: input, done: make(chan struct{}), confirmedNumbers: map[string]int{}}
	go started.follow(output)
	t.Cleanup(func() {
		command.Process.Kill()
		<-started.done
	})
	return started
}

func (w *worker) follow(output io.Reader) {
	defer close(w.done)
	reader := bufio.NewReader(output)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			break // A line cut short by a kill confirms nothing.
		}
		event, detail, _ := strings.Cut(strings.TrimSpace(line), " ")
		w.mutex.Lock()
		switch event {
		case "begin":
			w.startedCount++
		case "confirmed":
			writer, number, _ := strings.Cut(detail, " ")
			w.confirmedNumbers[writer], _ = strconv.Atoi(number)
		case "result":
			w.result = detail
		}
		w.mutex.Unlock()
	}
	w.command.Wait()
}

func (w *worker) started() int {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.startedCount
}

func (w *worker) confirmed() int { return sum(w.confirmedByName()) }

func (w *worker) confirmedByName() map[string]int {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	copied := map[string]int{}
	for writer, number := range w.confirmedNumbers {
		copied[writer] = number
	}
	return copied
}

func (w *worker) waitForConfirmed(count int) int {
	w.t.Helper()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if confirmed := w.confirmed(); confirmed >= count {
			return confirmed
		}
		select {
		case <-w.done:
			w.t.Fatalf("the worker stopped early: %s", w.result)
		default:
		}
	}
	w.t.Fatal("the worker confirmed too little in one minute")
	return 0
}

// kill ends the process at once (SIGKILL on Unix) and waits until its last report is read.
func (w *worker) kill() {
	w.t.Helper()
	w.command.Process.Kill()
	<-w.done
	hasStopped := w.command.ProcessState.Exited()
	if runtime.GOOS == "windows" { // It has no signals: a kill is an exit with the code 1. A worker that gives this code itself says why.
		hasStopped = w.command.ProcessState.ExitCode() != 1 || w.result != ""
	}
	if hasStopped {
		w.t.Fatalf("the worker stopped before the kill: %s", w.result)
	}
}

// finish lets the process end by itself and returns its result.
func (w *worker) finish() string {
	w.input.Close()
	<-w.done
	return w.result
}
