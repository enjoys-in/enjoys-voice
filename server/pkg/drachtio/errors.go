package drachtio

import (
	"errors"
	"fmt"
)

var (
	// ErrNotConnected is returned when no authenticated connection to
	// drachtio-server is available.
	ErrNotConnected = errors.New("drachtio: not connected")
	// ErrClosed is returned after Client.Close.
	ErrClosed = errors.New("drachtio: client closed")
	// ErrFinalResponseSent is returned when a second final response is sent
	// for the same request.
	ErrFinalResponseSent = errors.New("drachtio: final response already sent")
	// ErrDialogTerminated is returned for operations on a dialog that has ended.
	ErrDialogTerminated = errors.New("drachtio: dialog terminated")
)

// SipError reports a non-2xx final response (or a locally generated failure
// expressed as a SIP status, e.g. 487 when the caller cancels).
type SipError struct {
	Status int
	Reason string
	// Res is the response that caused the failure, when one was received.
	Res *ReceivedResponse
}

func (e *SipError) Error() string {
	return fmt.Sprintf("sip: %d %s", e.Status, e.Reason)
}

// ServerError is a request the drachtio server rejected (a "NOK" reply).
type ServerError struct {
	Reason string
}

func (e *ServerError) Error() string { return "drachtio: server rejected request: " + e.Reason }
