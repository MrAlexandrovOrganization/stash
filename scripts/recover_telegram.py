"""Reconcile one private Telegram Desktop export via a loopback Stash tunnel.

Default mode only reads. Apply requires a reviewed subset of a private plan.
The export itself, captions, paths and IDs never go to stdout or stderr.
"""
import argparse
import collections
import datetime as dt
import hashlib
import http.client
import json
import mimetypes
import os
from pathlib import Path
import secrets
import stat
import sys
import urllib.parse


LIMIT = 512 << 20


def require(condition):
    if not condition:
        raise ValueError("precondition failed")


def digest(stream, expected):
    sha = hashlib.sha256()
    total = 0
    while block := stream.read(256 << 10):
        total += len(block)
        require(total <= expected)
        sha.update(block)
    require(total == expected)
    return sha.hexdigest()


class Stash:
    def __init__(self, port):
        self.port = port

    def get(self, route, size=None):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=300)
        try:
            conn.request("GET", route)
            with conn.getresponse() as resp:
                require(resp.status == 200)
                if size is not None:
                    return digest(resp, size)
                return json.load(resp)
        finally:
            conn.close()

    def file(self, item):
        key = urllib.parse.quote(item["id"], safe="")
        return self.get(f"/items/{key}/file", item["size"])

    def inventory(self):
        items = {}
        total = None
        while total is None or len(items) < total:
            page = self.get(f"/items/page?limit=100&offset={len(items)}")
            if total is None:
                total = page["total"]
            require(page["total"] == total and (page["items"] or not total))
            for item in page["items"]:
                require(item["id"] not in items)
                items[item["id"]] = item
        require(len(items) == total)
        return items

    def upload(self, entry):
        fields = entry["fields"]
        boundary = secrets.token_hex(24)
        prefix = "".join(
            f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'
            for k, v in fields.items()
        )
        name = urllib.parse.quote(entry["name"], safe="")
        prefix += (f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; "
                   f"filename*=UTF-8''{name}\r\nContent-Type: {entry['mime']}\r\n\r\n")
        prefix = prefix.encode()
        suffix = f"\r\n--{boundary}--\r\n".encode()
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=600)
        try:
            with entry["path"].open("rb") as src:
                require(digest(src, entry["size"]) == fields["sha256"])
                src.seek(0)
                conn.putrequest("POST", "/telegram/items")
                conn.putheader("Content-Type", "multipart/form-data; boundary=" + boundary)
                conn.putheader("Content-Length", str(len(prefix) + entry["size"] + len(suffix)))
                conn.endheaders(prefix)
                conn.send(src)
                conn.send(suffix)
            with conn.getresponse() as resp:
                require(resp.status == 201)
                item = json.load(resp)
            require(self.file(item) == fields["sha256"])
            return item
        finally:
            conn.close()


def exported_file(root, relative):
    path = Path(relative)
    require(not path.is_absolute() and ".." not in path.parts)
    current = root
    for part in path.parts:
        current /= part
        require(not current.is_symlink())
    require(current.resolve().is_relative_to(root))
    if not current.is_file():
        return None
    require(current.stat().st_nlink == 1)
    return current


def read_chat(result, bot, owner):
    require(bot > 0 and owner > 0 and bot != owner and not result.is_symlink())
    data = json.loads(result.read_bytes())
    require(data.get("type") in ("bot_chat", "personal_chat") and int(data["id"]) == bot)
    require("chats" not in data and isinstance(data["messages"], list))
    entries = {}
    root = result.resolve().parent
    for m in data["messages"]:
        if m["type"] != "message" or m.get("from_id") != f"user{owner}":
            continue
        if not ("photo" in m or "file" in m):
            continue
        media = m.get("media_type", "photo" if "photo" in m else "file")
        if media not in ("photo", "video_file", "animation", "file"):
            continue
        msg_id = int(m["id"])
        require(msg_id > 0 and msg_id not in entries)
        sent = dt.datetime.fromtimestamp(int(m["date_unixtime"]), dt.timezone.utc)
        group = str(m.get("media_group_id") or m.get("grouped_id") or "")
        row = entries[msg_id] = dict(month=sent.strftime("%Y-%m"), group=group,
                                      status="unavailable", kind=media)
        relative = m.get("photo") or m.get("file")
        if not relative:
            continue
        path = exported_file(root, relative)
        if path is None:
            continue
        size = path.stat().st_size
        expected = m.get("photo_size" if "photo" in m else "file_size")
        if size == 0 or (expected is not None and size != int(expected)):
            row["status"] = "incomplete"
            continue
        if size > LIMIT:
            row["status"] = "oversize"
            continue
        caption = m.get("text", "")
        if isinstance(caption, list):
            caption = "".join(part if isinstance(part, str) else part["text"] for part in caption)
        require(isinstance(caption, str))
        name = m.get("file_name") or path.name
        require(name not in ("", ".", "..") and "/" not in name and "\\" not in name
                and all(ord(c) >= 32 and ord(c) != 127 for c in name))
        mime = m.get("mime_type") or mimetypes.guess_type(name)[0] or "application/octet-stream"
        require(mime.isascii() and all(32 < ord(c) < 127 for c in mime))
        with path.open("rb") as src:
            sha = digest(src, size)
        fields = dict(telegram_origin="desktop_export", telegram_chat_id=bot,
                      telegram_message_id=msg_id, telegram_sent_at=sent.isoformat(),
                      telegram_media_group_id=group, original_caption=caption,
                      description=" ".join(w for w in caption.split() if not w.startswith("#")),
                      tags=",".join(w[1:] for w in caption.split() if w.startswith("#") and len(w)>1),
                      sha256=sha, media_type=media,
                      file_unique_id=m.get("file_unique_id") or "")
        row.update(status="candidate", fields=fields, path=path, name=name, mime=mime, size=size)
    return entries


def reconcile(stash, entries):
    inventory = stash.inventory()
    sizes = {e["size"] for e in entries.values() if "size" in e}
    by_hash = collections.Counter()
    by_unique = collections.defaultdict(set)
    for item in inventory.values():
        sha = stash.file(item) if item["size"] in sizes else None
        if sha:
            by_hash[sha] += 1
        if item.get("file_unique_id"):
            by_unique[item["file_unique_id"]].add(sha)
    # Pagination must have observed a stable inventory, including immutable keys.
    def snapshot(items):
        return {key: (i["storage_path"], i["size"], i.get("file_unique_id"))
                for key, i in items.items()}
    require(snapshot(inventory) == snapshot(stash.inventory()))
    months = collections.defaultdict(collections.Counter)
    groups = collections.defaultdict(set)
    seen = set()
    for row in entries.values():
        count = months[row["month"]]
        if "fields" in row:
            fields = row["fields"]
            sha = fields["sha256"]
            unique = fields["file_unique_id"]
            if unique in by_unique and by_unique[unique] != {sha}:
                row["status"] = "identity_conflict"
            elif by_hash[sha]:
                row["status"] = "existing" if by_hash[sha] == 1 else "existing_duplicates"
            if sha in seen:
                count["repeat_sends"] += 1
            seen.add(sha)
        count[row["status"]] += 1
        if row["group"]:
            groups[row["group"]].add(row["status"].startswith("existing"))
    return dict(items=len(inventory), months=months,
                partial_groups=sum(len(g) > 1 for g in groups.values()))


def review_row(entry):
    fields = entry["fields"]
    # Bind approval to all metadata and bytes without writing captions/paths.
    proof = json.dumps([fields, entry["name"], entry["mime"]], sort_keys=True).encode()
    return dict(message=fields["telegram_message_id"], sent_at=fields["telegram_sent_at"],
                kind=entry["kind"], size=entry["size"], proof=hashlib.sha256(proof).hexdigest())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("result", type=Path)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--bot", type=int, required=True)
    parser.add_argument("--owner", type=int, required=True)
    parser.add_argument("--web", action="store_true", help="single-chat JSON assembled from verified Telegram Web downloads and original send times")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--plan", type=Path, help="write new private JSON plan, no upload")
    mode.add_argument("--apply", type=Path, help="approved subset, one to ten events")
    args = parser.parse_args()
    entries = read_chat(args.result, args.bot, args.owner)
    if args.web:
        for entry in entries.values():
            if "fields" in entry:
                entry["fields"]["telegram_origin"] = "telegram_web"
    stash = Stash(args.port)
    summary = reconcile(stash, entries)
    print(json.dumps(summary, sort_keys=True), flush=True)
    if args.plan:
        rows = [review_row(e) for e in entries.values() if e["status"] == "candidate"]
        with os.fdopen(os.open(args.plan, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w") as out:
            json.dump(rows, out, indent=2)
    if args.apply:
        info = args.apply.lstat()
        require(stat.S_ISREG(info.st_mode) and not info.st_mode & 0o077 and info.st_uid == os.getuid())
        approved = json.loads(args.apply.read_bytes())
        require(1 <= len(approved) <= 10 and len(set(a["message"] for a in approved)) == len(approved))
        batch = []
        for a in approved:
            entry = entries[a["message"]]
            require(entry["status"] in ("candidate", "existing") and a == review_row(entry))
            batch.append(entry)
        for entry in batch:
            stash.upload(entry)
        print(json.dumps(dict(receipts_verified=len(batch))))


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        sys.exit(f"Stopped ({type(exc).__name__}). Check inventory and receipts before retry.")
