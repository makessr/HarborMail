package server

import (
	"errors"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/server"
)

// imapMetadataExtensions answers the discovery commands clients issue before
// they decide how to synchronise: NAMESPACE (RFC 2342), ID (RFC 2971) and
// ENABLE (RFC 5161). Harbor Mail has one personal namespace whose hierarchy
// delimiter is "/", no other-user or shared namespaces, and no extension that
// requires enabling, so each handler returns a fixed answer instead of a
// feature. Advertising them replaces the "BAD Unknown command" a strict client
// used to get and makes the server's own identity visible to it.
type imapMetadataExtensions struct {
	version string
}

func (imapMetadataExtensions) Capabilities(server.Conn) []string {
	return []string{"NAMESPACE", "ID", "ENABLE"}
}

func (ext imapMetadataExtensions) Command(name string) server.HandlerFactory {
	switch name {
	case "NAMESPACE":
		return func() server.Handler { return &imapNamespace{} }
	case "ID":
		return func() server.Handler { return &imapID{version: ext.version} }
	case "ENABLE":
		return func() server.Handler { return &imapEnable{} }
	}
	return nil
}

type imapNamespace struct{}

func (*imapNamespace) Parse(fields []interface{}) error {
	if len(fields) != 0 {
		return errors.New("NAMESPACE does not accept arguments")
	}
	return nil
}

// Handle replies with the personal namespace only: the mailbox root has no
// prefix, the hierarchy delimiter is "/", and there are no shared namespaces.
func (*imapNamespace) Handle(conn server.Conn) error {
	if conn.Context().User == nil {
		return server.ErrNotAuthenticated
	}
	return conn.WriteResp(imap.NewUntaggedResp([]interface{}{
		imap.RawString("NAMESPACE"),
		[]interface{}{[]interface{}{"", "/"}},
		nil,
		nil,
	}))
}

type imapID struct {
	version string
}

func (*imapID) Parse(fields []interface{}) error {
	if len(fields) > 1 {
		return errors.New("ID accepts at most one argument")
	}
	return nil
}

// Handle reports the server identity. The client's own ID list is read by the
// parser and discarded: Harbor Mail has nothing to adapt to it.
func (h *imapID) Handle(conn server.Conn) error {
	version := h.version
	if version == "" {
		version = "unknown"
	}
	return conn.WriteResp(imap.NewUntaggedResp([]interface{}{
		imap.RawString("ID"),
		[]interface{}{"name", "Harbor Mail", "version", version, "vendor", "Harbor Mail"},
	}))
}

type imapEnable struct{}

func (*imapEnable) Parse(fields []interface{}) error {
	for _, field := range fields {
		if _, ok := field.(string); !ok {
			return errors.New("ENABLE expects extension names")
		}
	}
	return nil
}

// Handle accepts the command and enables nothing: CONDSTORE, QRESYNC and
// UTF8=ACCEPT are not implemented, and RFC 5161 allows an empty enabled set.
func (*imapEnable) Handle(conn server.Conn) error {
	if conn.Context().User == nil {
		return server.ErrNotAuthenticated
	}
	return conn.WriteResp(imap.NewUntaggedResp([]interface{}{imap.RawString("ENABLED")}))
}
