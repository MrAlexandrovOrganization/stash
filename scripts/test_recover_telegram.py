import json
from pathlib import Path
import tempfile
import unittest

from recover_telegram import read_chat


class ExportPrivacyTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.result = self.root / "result.json"

    def read(self, **overrides):
        data = dict(id=19, type="bot_chat", messages=[])
        data.update(overrides)
        self.result.write_text(json.dumps(data))
        return read_chat(self.result, 19, 20)

    def test_only_one_chat(self):
        for other in (dict(type="private_group"), dict(id=21), dict(chats={})):
            with self.assertRaises(ValueError):
                self.read(**other)

    def test_path_escape(self):
        (self.root / "alias").symlink_to(self.result)
        for path in ("../escape", "/etc/passwd", "alias"):
            with self.assertRaises(ValueError):
                self.read(messages=[dict(type="message", from_id="user20", id=1,
                                         photo=path, date_unixtime="1700000000")])

    def test_unrelated_or_unsupported(self):
        for msg in (dict(from_id="user19", photo="../escape"),
                    dict(from_id="user20", file="../escape", media_type="voice_message")):
            self.assertEqual(self.read(messages=[dict(type="message", **msg)]), {})
