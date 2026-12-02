"""Local-only IMAPS initial sync diagnostic. Requires Harbor Mail and OpenSSL."""

import imaplib
import json
import os
from pathlib import Path
from queue import Empty, Queue
import re
import smtplib
import ssl
import subprocess
import sys
import tempfile
from threading import Thread
import time


HOST = "127.0.0.1"
OWNER = "sync@harbor.test"
PASSWORD = "synthetic-sync-password"
TEST_LIMIT_MIB = 12
MAIL = (b"From: Fixture <sender@example.test>\r\nTo: sync@harbor.test\r\n"
        b"Subject: Synthetic sync fixture\r\nMessage-ID: <sync-1@example.test>\r\n"
        b"Date: Tue, 1 Dec 2026 10:00:00 +0000\r\nMIME-Version: 1.0\r\n"
        b"Content-Type: text/plain; charset=utf-8\r\n\r\nSynthetic fixture body.\r\n")


def require(condition, reason):
    if not condition:
        raise AssertionError(reason)


def ok(reply, step):
    status, data = reply
    require(status == "OK", f"{step}: {status}")
    return data


def connect(port, tls):
    return imaplib.IMAP4_SSL(HOST, port, ssl_context=tls, timeout=10)


def login(client):
    require("AUTH=LOGIN" in client.capabilities, "missing AUTH=LOGIN")
    answers = iter([OWNER.encode(), PASSWORD.encode()])
    ok(client.authenticate("LOGIN", lambda prompt: next(answers)), "AUTHENTICATE LOGIN")
    return set(ok(client.capability(), "CAPABILITY")[0].upper().split())


def folders(reply, command):
    found = {}
    for row in ok(reply, command):
        attrs, tail = row.split(b") ", 1)
        delimiter, name = tail.split(b" ", 1)
        require(delimiter.strip(b'"') == b"/", f"{command}: unexpected delimiter")
        found[name.strip(b'"').upper()] = set(attrs.lstrip(b"(").upper().split())
    return found


def status(client, folder, keys):
    data = ok(client.status(folder, "(" + keys + ")"), "STATUS " + folder)
    return {k.decode(): int(v) for k, v in re.findall(rb"([A-Z]+) (\d+)", data[0].upper())}


def selected(client, readonly, count):
    require(ok(client.select("INBOX", readonly=readonly), "EXAMINE/SELECT") == [str(count).encode()],
            "incorrect EXISTS count")
    validity = int(client.response("UIDVALIDITY")[1][0])
    next_uid = int(client.response("UIDNEXT")[1][0])
    require(validity > 0 and next_uid > 0, "missing UID state")
    return validity, next_uid


def search(client):
    return ok(client.uid("SEARCH", None, "ALL"), "UID SEARCH")[0].split()


def wait_line(client, predicate, step):
    while True:
        line = client.readline()
        require(line and not line.startswith(b"* BYE"), step + ": disconnected")
        if predicate(line):
            return
        require(line.startswith(b"* "), step + ": unexpected completion")


def verify(ports, tls):
    with connect(ports["IMAPS"], tls) as client:
        caps = login(client)
        print("Post-auth CAPABILITY:", b" ".join(sorted(caps)).decode())
        root = folders(client.list('""', '""'), "LIST root")
        require(b"\\NOSELECT" in root.get(b"", set()), "missing root hierarchy")
        listed = folders(client.list('""', '"*"'), "LIST")
        subscribed = folders(client.lsub('""', '"*"'), "LSUB")
        require(listed.keys() == subscribed.keys() and b"INBOX" in listed, "folder list mismatch")
        for name in (b"SENT", b"DRAFTS", b"ARCHIVE", b"JUNK", b"TRASH"):
            require(b"\\" + name in listed.get(name, set()), "missing special folder role")
        info = status(client, "INBOX", "MESSAGES UNSEEN UIDVALIDITY UIDNEXT")
        validity, next_uid = selected(client, True, 0)
        require(info == dict(MESSAGES=0, UNSEEN=0, UIDNEXT=next_uid, UIDVALIDITY=validity),
                "STATUS disagrees with EXAMINE")
        require(search(client) == [], "nonempty UID SEARCH on empty inbox")
        require(ok(client.uid("FETCH", "1:*", "(UID FLAGS RFC822.SIZE)"), "empty UID FETCH") == [None],
                "unexpected empty mailbox FETCH data")
        print("PASS empty INBOX: LIST/LSUB and five roles, STATUS, EXAMINE, UID SEARCH/FETCH")

        # Python 3.12 imaplib has no public IDLE method. Consume the two tags
        # here before returning the socket to imaplib's normal command parser.
        require(b"IDLE" in caps, "missing IDLE capability")
        client.send(b"Z01 IDLE\r\n")
        wait_line(client, lambda s: s.startswith(b"+"), "IDLE continuation")
        with smtplib.SMTP(HOST, ports["SMTP"], timeout=10) as smtp:
            require(smtp.sendmail("sender@example.test", [OWNER], MAIL) == {}, "SMTP delivery")
        wait_line(client, lambda s: s.rstrip() == b"* 1 EXISTS", "IDLE notification")
        client.send(b"DONE\r\nZ02 NOOP\r\n")
        for tag in (b"Z01", b"Z02"):
            wait_line(client, lambda s: s.startswith(tag + b" OK"), "DONE/NOOP")
        uids = search(client)
        require(len(uids) == 1 and int(uids[0]) >= next_uid, "incorrect delivery UID")
        print("PASS live update: SMTP delivery, unsolicited 1 EXISTS, DONE and pipelined NOOP")

    with connect(ports["IMAPS"], tls) as client:
        caps = login(client)
        validity2, next_uid2 = selected(client, False, 1)
        require(validity2 == validity and next_uid2 > int(uids[0]) and search(client) == uids,
                "UID state changed on reconnect")
        data = ok(client.uid("FETCH", uids[0], "(UID FLAGS RFC822.SIZE INTERNALDATE ENVELOPE BODYSTRUCTURE)"),
                  "metadata UID FETCH")[0]
        for field in (b"FLAGS (", b"INTERNALDATE ", b"ENVELOPE (", b"BODYSTRUCTURE ("):
            require(field in data, "missing FETCH metadata field")
        require(re.search(rb"\bUID (\d+)\b", data)[1] == uids[0] and
                int(re.search(rb"RFC822\.SIZE (\d+)", data)[1]) >= len(MAIL), "incorrect UID or size")
        for section, expected in (("HEADER.FIELDS (SUBJECT MESSAGE-ID)", b"Message-ID: <sync-1@example.test>"),
                                  ("TEXT", b"Synthetic fixture body.")):
            fetched = ok(client.uid("FETCH", uids[0], f"(BODY.PEEK[{section}])"), "body UID FETCH")
            require(any(isinstance(row, tuple) and expected in row[1] for row in fetched),
                    "wrong header/body literal")
        require(ok(client.uid("SEARCH", None, "UNSEEN"), "UID SEARCH UNSEEN")[0].split() == uids,
                "BODY.PEEK marked message read")
        print("PASS reconnect: stable UIDVALIDITY and UID, advanced UIDNEXT; metadata, headers, body and unread flag")

        require(b"APPENDLIMIT" in caps, "missing per-mailbox APPENDLIMIT capability")
        draft_limit = status(client, "Drafts", "APPENDLIMIT")["APPENDLIMIT"]
        sent_limit = status(client, "Sent", "APPENDLIMIT")["APPENDLIMIT"]
        ok(client.append("Drafts", r"(\Draft)", None, MAIL), "APPEND Drafts")
        require(status(client, "Drafts", "MESSAGES")["MESSAGES"] == 1, "draft not persisted")
        sent_status, _ = client.append("Sent", r"(\Seen)", None, MAIL)
        require(sent_status == "NO" and status(client, "Sent", "MESSAGES")["MESSAGES"] == 0,
                "unexpected APPEND policy for Sent")
        print(f"Drafts: APPENDLIMIT={draft_limit}, APPEND {len(MAIL)} bytes OK; "
              f"Sent: APPENDLIMIT={sent_limit}, APPEND {sent_status}")
        require(draft_limit == TEST_LIMIT_MIB << 20 and sent_limit == 0,
                "advertised APPENDLIMIT disagrees with configured mailbox policy")
        return True


def run(binary, directory):
    cert, key = directory / "cert.pem", directory / "key.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
                    "-keyout", str(key), "-out", str(cert)], check=True, capture_output=True)
    tls = ssl.create_default_context(cafile=cert)
    digest = subprocess.check_output([binary, "hash-password"], input=PASSWORD + "\n", text=True).strip()
    env = {k: v for k, v in os.environ.items() if not k.startswith("HARBOR_")}
    env.update(HARBOR_DOMAIN="harbor.test", HARBOR_ACCOUNTS=json.dumps({OWNER: digest}),
               HARBOR_CERT=str(cert), HARBOR_KEY=str(key), HARBOR_DB=str(directory / "mail.db"),
               HARBOR_WEB=HOST + ":0", HARBOR_SMTP=HOST + ":0", HARBOR_IMAPS=HOST + ":0",
               HARBOR_DIRECT_MX="false", HARBOR_MAX_MESSAGE_MIB=str(TEST_LIMIT_MIB))
    proc = subprocess.Popen([binary], cwd=directory, env=env, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, text=True)
    try:
        events = Queue()

        def listeners():
            for line in proc.stdout:
                m = re.search(r"\b(IMAPS|SMTP) listening on 127\.0\.0\.1:(\d+)", line)
                if m:
                    events.put((m[1], int(m[2])))
            events.put(None)

        Thread(target=listeners, daemon=True).start()
        ports = {}
        end = time.monotonic() + 20
        while len(ports) < 2:
            try:
                event = events.get(timeout=max(0, end - time.monotonic()))
            except Empty:
                raise RuntimeError("timeout starting local SMTP/IMAPS listeners") from None
            require(event is not None, "local server stopped before both listeners started")
            ports[event[0]] = event[1]
        return verify(ports, tls)
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: test-imap-sync.py HARBOR-MAIL-BINARY")
    with tempfile.TemporaryDirectory(prefix="harbor-imap-sync-") as temp:
        passed = run(str(Path(sys.argv[1]).resolve()), Path(temp))
    raise SystemExit(0 if passed else 1)
