package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"

	"github.com/ncruces/go-sqlite3"
	sqlite "github.com/ncruces/go-sqlite3/driver"
)

// The SQLite library panics when it runs out of the memory that one connection can use, 256 MB. A panic inside
// database/sql leaves a lock taken that the rollback then waits for without end, and the connection keeps its locks on
// the database. So every call that database/sql makes to the library goes through this file, which turns a panic into an
// error. After that, the connection is not used again: database/sql closes it, which undoes its transaction.

// errLibraryFailed means that the library panicked. The transaction is usually not saved, but it can be: the library may
// have failed after the commit, while SQLite tidied its log. So repeating a change can make it twice.
var errLibraryFailed = errors.New("the SQLite library failed")

// catch calls the library and turns a panic into errLibraryFailed.
func catch(call func() error) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("%w: %v", errLibraryFailed, cause)
		}
	}()
	return call()
}

// guardedConnector opens guarded connections and gives them their settings.
type guardedConnector struct {
	driver.Connector
	configure func(*sqlite3.Conn) error
}

func (c guardedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	opened, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	connection := &guardedConn{libraryConn: opened.(libraryConn)}
	err = connection.guard(func() error {
		raw := connection.Raw()
		previous := raw.SetInterrupt(ctx)
		defer raw.SetInterrupt(previous)
		return c.configure(raw)
	})
	if err != nil {
		return nil, errors.Join(err, connection.Close())
	}
	return connection, nil
}

// libraryConn is what a connection of the library offers. database/sql looks for each of these interfaces.
type libraryConn interface {
	sqlite.Conn
	driver.ExecerContext
	driver.NamedValueChecker
	driver.SessionResetter
	driver.Validator
}

// guardedConn is used by one goroutine at a time: database/sql holds a lock during every call.
type guardedConn struct {
	libraryConn       // The only other method that database/sql calls is CheckNamedValue, which does not reach SQLite.
	failure     error // Not nil after a panic. The state of the connection is then unknown.
}

func (c *guardedConn) guard(call func() error) error {
	if c.failure != nil {
		return c.failure
	}
	err := catch(call)
	if errors.Is(err, errLibraryFailed) {
		c.failure = err
	}
	if errors.Is(err, sqlite3.BUSY) {
		return fmt.Errorf("%w (%w)", ErrLocked, err)
	}
	return err
}

func guarded[T any](c *guardedConn, call func() (T, error)) (result T, err error) {
	err = c.guard(func() (err error) {
		result, err = call()
		return err
	})
	return result, err
}

// IsValid makes database/sql close the connection after a failure.
func (c *guardedConn) IsValid() bool { return c.failure == nil && c.libraryConn.IsValid() }

func (c *guardedConn) ResetSession(ctx context.Context) error {
	return c.guard(func() error { return c.libraryConn.ResetSession(ctx) })
}

func (c *guardedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return guarded(c, func() (driver.Stmt, error) {
		statement, err := c.libraryConn.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}
		return guardedStatement{statement.(libraryStatement), c}, nil
	})
}

func (c *guardedConn) ExecContext(ctx context.Context, query string, arguments []driver.NamedValue) (driver.Result, error) {
	return guarded(c, func() (driver.Result, error) { return c.libraryConn.ExecContext(ctx, query, arguments) })
}

func (c *guardedConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	return guarded(c, func() (driver.Tx, error) {
		transaction, err := c.libraryConn.BeginTx(ctx, options)
		if err != nil {
			return nil, err
		}
		return guardedTransaction{transaction, c}, nil
	})
}

// Close also works after a failure.
func (c *guardedConn) Close() error {
	// The library does not close a connection, nor release its locks, while a statement is open. If the panic came from
	// inside SQLite, the connection is not valid, no statement can be closed, and the library only closes the files.
	for _, statement := range slices.Collect(c.Raw().Stmts()) {
		if c.libraryConn.IsValid() {
			catch(statement.Close)
		}
	}
	err := catch(c.libraryConn.Close)
	if errors.Is(err, errLibraryFailed) {
		err = catch(c.libraryConn.Close)
	}
	return err
}

type guardedTransaction struct {
	transaction driver.Tx
	connection  *guardedConn
}

func (t guardedTransaction) Commit() error   { return t.connection.guard(t.transaction.Commit) }
func (t guardedTransaction) Rollback() error { return t.connection.guard(t.transaction.Rollback) }

type libraryStatement interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
	driver.NamedValueChecker
}

type guardedStatement struct {
	libraryStatement // As for guardedConn.
	connection       *guardedConn
}

func (s guardedStatement) Close() error { return s.connection.guard(s.libraryStatement.Close) }

func (s guardedStatement) NumInput() int {
	count, err := guarded(s.connection, func() (int, error) { return s.libraryStatement.NumInput(), nil })
	if err != nil {
		return -1 // Unknown. The next call returns the error.
	}
	return count
}

func (s guardedStatement) ExecContext(ctx context.Context, arguments []driver.NamedValue) (driver.Result, error) {
	return guarded(s.connection, func() (driver.Result, error) { return s.libraryStatement.ExecContext(ctx, arguments) })
}

func (s guardedStatement) QueryContext(ctx context.Context, arguments []driver.NamedValue) (driver.Rows, error) {
	return guarded(s.connection, func() (driver.Rows, error) {
		rows, err := s.libraryStatement.QueryContext(ctx, arguments)
		if err != nil {
			return nil, err
		}
		return guardedRows{rows, s.connection}, nil
	})
}

type guardedRows struct {
	rows       driver.Rows
	connection *guardedConn
}

func (r guardedRows) Columns() []string {
	names, _ := guarded(r.connection, func() ([]string, error) { return r.rows.Columns(), nil }) // Next returns the error.
	return names
}

func (r guardedRows) Next(values []driver.Value) error {
	return r.connection.guard(func() error { return r.rows.Next(values) })
}

func (r guardedRows) Close() error { return r.connection.guard(r.rows.Close) }
