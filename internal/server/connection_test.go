package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func TestTheConnectionIsForTheOwner(t *testing.T) {
	r := newServer(t)
	r.asOwner("GET", "/api/v2/connection", "").require(http.StatusOK, `"state":"not_connected"`, `"connection":null`, `"waiting":[]`, `"problems":[]`)

	asked := 0
	r = newServerWith(t, r.key, func(s *settings) {
		s.options.SyncState = func(context.Context) (exchange.SyncState, error) {
			if asked++; asked > 1 {
				return exchange.SyncState{}, errors.New("a secret of the database")
			}
			state := exchange.NewSyncState("works", "sync works")
			state.Connection = &exchange.Connection{Address: "https://notes.example.org", Name: "laptop", DeviceID: "DEVICE"}
			return state, nil
		}
	})
	device := r.device("phone")
	for _, level := range []notes.Access{notes.ReadAccess, notes.AppendAccess, notes.WriteAccess} {
		r.ask("GET", "/api/v2/connection", "", r.token(level.String(), level)).require(http.StatusForbidden, `"error":"forbidden"`)
	}
	if answer := r.ask("GET", "/api/v2/connection", "", device); answer.status < http.StatusBadRequest {
		t.Errorf("a device gets %d %s", answer.status, answer.body)
	}
	r.ask("GET", "/api/v2/connection", "").require(http.StatusUnauthorized)
	if asked > 0 {
		t.Errorf("the state was asked for %d times for others than the owner", asked)
	}
	r.asOwner("GET", "/api/v2/connection", "").require(http.StatusOK, `"address":"https://notes.example.org"`, `"state":"works"`)
	r.asOwner("GET", "/api/v2/connection", "").require(http.StatusInternalServerError)
}

func TestOnlyTheOwnerAsksForASync(t *testing.T) {
	const path = "/api/v2/connection/sync"
	r := newServer(t)
	r.asOwner("POST", path, "").require(http.StatusOK, `"state":"not_connected"`, `"syncing":false`)

	asked := 0
	r = newServerWith(t, r.key, func(s *settings) {
		s.options.SyncNow = func() { asked++ }
		s.options.SyncState = func(context.Context) (exchange.SyncState, error) {
			state := exchange.NewSyncState("works", "sync works")
			state.Syncing = asked > 0
			return state, nil
		}
	})
	device := r.device("phone")
	for _, level := range []notes.Access{notes.ReadAccess, notes.AppendAccess, notes.WriteAccess} {
		r.ask("POST", path, "", r.token(level.String(), level)).require(http.StatusForbidden, `"error":"forbidden"`)
	}
	if answer := r.ask("POST", path, "", device); answer.status < http.StatusBadRequest {
		t.Errorf("a device gets %d %s", answer.status, answer.body)
	}
	r.ask("POST", path, "").require(http.StatusUnauthorized)
	r.asOwner("POST", path, `{"force":true}`).require(http.StatusBadRequest)
	r.asOwner("GET", "/api/v2/connection", "").require(http.StatusOK, `"syncing":false`)
	if asked > 0 {
		t.Errorf("a sync was asked for %d times by others than the owner", asked)
	}
	r.asOwner("POST", path, "").require(http.StatusOK, `"syncing":true`, `"state":"works"`)
	r.asOwner("GET", "/api/v2/connection", "").require(http.StatusOK, `"syncing":true`)
	if asked != 1 {
		t.Errorf("one call asked for %d syncs", asked)
	}
}
