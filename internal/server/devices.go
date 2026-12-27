package server

import (
	"errors"
	"fmt"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
)

func listDevices(q *request) (any, error) {
	devices, err := q.server.Access.Devices(q.Context(), q.visitor.viewer)
	return pageOf(q, devices, err, exchange.NewDevice)
}

func makePairingCode(q *request, _ emptyRequest) (any, error) {
	code, expires, err := q.server.Access.ReplacePairingCode(q.Context(), q.visitor.viewer, q.server.site.origin)
	if errors.Is(err, access.ErrBadAddress) {
		return nil, fmt.Errorf("--public-url of this server: %w", err)
	}
	if err != nil {
		return nil, err
	}
	return exchange.PairingCode{Code: code.String(), Expires: exchange.Moment(expires)}, nil
}

func removeDevice(q *request) (any, error) {
	removed, err := q.server.Access.RemoveDevice(q.Context(), q.visitor.viewer, q.PathValue("device"))
	return exchange.NewDevice(removed), err
}

type pairRequest struct {
	Secret string `json:"secret"`
	Name   string `json:"name"`
}

// pairDevice answers the same to a wrong, a used and an old code.
func pairDevice(q *request, body pairRequest) (any, error) {
	// Read first: once the code is used, nothing may fail any more.
	identity, err := q.server.Access.Identity(q.Context())
	if err != nil {
		return nil, err
	}
	paired, token, err := q.server.Access.PairDevice(q.Context(), body.Secret, body.Name)
	if errors.Is(err, access.ErrDenied) {
		return nil, q.server.countWrongSecret(q.Request, failed(exchange.KindUnauthorized, "this pairing code is not accepted: it is wrong, was used already or is too old"))
	}
	if err != nil {
		return nil, err
	}
	return exchange.PairedDevice{ID: paired.ID, Name: paired.Name, Token: token, ServerID: identity}, nil
}

func describeSync(q *request) (any, error) {
	identity, err := q.server.Access.Identity(q.Context())
	return exchange.SyncServer{Protocol: exchange.SyncProtocol, ServerID: identity, Time: exchange.Moment(time.Now()), Device: q.visitor.device.Name}, err
}
