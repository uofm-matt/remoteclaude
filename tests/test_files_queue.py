"""The files page's upload queue, run as the browser runs it: the real rendered script under
node with DOM/XHR stubs (tests/js/files_page_driver.cjs), which counts PUTs per target. The
queue's failure modes are all browser-side, so only this can see them."""

import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import rc_config
import rc_share

DRIVER = Path(__file__).resolve().parent / "js" / "files_page_driver.cjs"


class FilesQueueTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not (node := shutil.which("node")):
            raise unittest.SkipTest("node not installed")
        share = os.path.realpath(tempfile.mkdtemp())
        cls.addClassCleanup(shutil.rmtree, share, True)
        cls.addClassCleanup(setattr, rc_config, "SHARE", rc_config.SHARE)
        rc_config.SHARE = share
        out = rc_share.share_page(share, "").decode()
        script = os.path.join(share, "page.js")
        Path(script).write_text(re.search(r"<script>(.*)</script>", out, re.S).group(1))
        run = subprocess.run([node, DRIVER, script], capture_output=True, text=True)
        assert run.returncode == 0, run.stderr
        cls.seen = {d["name"]: d for d in map(json.loads, run.stdout.splitlines())}

    def test_one_batch_at_a_time_and_late_picks_survive(self):
        o = self.seen["overlap"]
        during, late, pulled, after = o["during"], o["late"], o["pulled"], o["after"]
        self.assertTrue(during["picker_locked"])
        # no upload button to tap mid-batch, even once a stray pick has queued something
        self.assertIsNone(during["queue"])
        self.assertIsNone(late["queue"])
        # a name already sending is refused even when it differs only in case
        self.assertIn("A.bin is uploading now", late["status"])
        # an unconfirmed pull-to-refresh mid-batch does not reload the batch away...
        self.assertEqual(pulled["reloads"], 0)
        # the second tap started nothing: each file went up once, never two PUTs at once
        self.assertEqual(after["puts"], {"/files/a.bin": 1, "/files/b.bin": 1})
        self.assertEqual(after["max_concurrent"], 1)
        # the late pick is still queued, so the page did not reload it away, and says so
        self.assertEqual((after["reloads"], after["pending"]), (0, ["c.bin"]))
        self.assertEqual(after["status"], "2 uploaded")
        self.assertFalse(after["picker_locked"])

    def test_the_app_service_progress_shows_and_a_finished_batch_reloads_once(self):
        v = self.seen["native_upload"]
        self.assertIn("1/2 a.bin 40%", v["running"])
        self.assertIn("2/2 b.bin 5%", v["second"])
        self.assertIn("2 uploaded", v["finished"])
        self.assertEqual(v["reloaded"], 1)
        self.assertEqual(v["again"], 1)  # the repeat of an idle report does nothing
        self.assertEqual(
            v["failed_only_reloads"], 0
        )  # nothing stored, nothing new to list
        self.assertEqual(
            v["idle_status"], ""
        )  # an idle report on a fresh page says nothing

    def test_a_confirmed_pull_still_reloads(self):
        self.assertEqual(
            self.seen["pull_confirmed"]["reloads"], 1
        )  # ...a confirmed one does

    def test_a_repick_replaces_the_queued_copy_and_empty_files_are_refused(self):
        v = self.seen["refused"]
        # one entry per name, folded the way APFS folds it: the newest pick wins
        self.assertEqual(v["pending"], ["img.JPG"])
        self.assertIn("img.JPG replaced the queued copy", v["status"])
        self.assertNotIn(
            "IMG.jpg replaced", v["status"]
        )  # an identical repeat says nothing
        self.assertIn("empty.txt is empty", v["status"])

    def test_a_failed_file_stays_queued_ahead_of_a_late_pick(self):
        v = self.seen["partial"]
        self.assertEqual((v["reloads"], v["pending"]), (0, ["b.bin", "c.bin"]))
        self.assertIn("1 uploaded, 1 failed", v["status"])

    def test_a_throw_fails_the_rest_of_the_batch_without_wedging_the_page(self):
        v = self.seen["thrown"]
        self.assertIsNone(v["escaped"])
        self.assertFalse(v["picker_locked"])
        self.assertEqual(v["pending"], ["bad\ud800.bin"])
        self.assertIn("1 uploaded, 1 failed", v["status"])

    def test_the_overlay_without_a_busy_hook_just_reloads(self):
        v = self.seen["pull_no_hook"]  # the launcher page has no window.rcBusy
        self.assertEqual((v["reloads"], v["confirms"]), (1, 0))

    def test_a_delete_mid_batch_is_refused_before_asking(self):
        v = self.seen["del_busy"]
        self.assertEqual((v["confirms"], v["deletes"]), (0, 0))
        self.assertIn("wait for the transfer", v["status"])

    def test_a_download_is_not_reloaded_away(self):
        v = self.seen["downloading"]
        self.assertEqual((v["confirms"], v["reloads"], v["deletes"]), (1, 0, 0))

    def test_a_batch_that_ends_does_not_reload_a_download_away(self):
        v = self.seen["batch_ends_in_a_download"]
        self.assertEqual((v["reloads"], v["pending"]), (0, []))

    def test_a_delete_landing_after_a_failed_batch_keeps_the_queue(self):
        v = self.seen["del_after_batch"]
        self.assertEqual((v["removed"], v["reloads"]), (["old.txt"], 0))
        self.assertEqual(v["pending"], ["b.bin"])

    def test_a_refused_delete_keeps_the_row_and_an_idle_one_reloads(self):
        v = self.seen["del_status"]
        self.assertEqual((v["after403"]["removed"], v["after403"]["reloads"]), ([], 0))
        self.assertIn("could not delete keep.txt", v["after403"]["status"])
        self.assertEqual(v["afterOk"]["reloads"], 1)

    def test_a_clean_batch_reloads_the_listing(self):
        self.assertEqual(self.seen["success"]["reloads"], 1)

    def test_a_200_that_stored_nothing_is_a_failure(self):
        v = self.seen["short_write"]
        self.assertEqual((v["reloads"], v["pending"]), (0, ["a.bin"]))
        self.assertIn("0 uploaded, 1 failed", v["status"])
        self.assertLessEqual(v["puts"]["/files/a.bin"], 8)  # it gives up

    def test_a_name_too_long_for_the_temp_file_is_refused_at_pick(self):
        v = self.seen["long_name"]
        self.assertEqual(v["pending"], ["n" * 231 + ".bin"])  # 235 bytes fits
        self.assertIn("too long a name", v["status"])  # 236, in 120 characters

    def test_a_webview_without_the_app_tag_is_left_to_navigate(self):
        v = self.seen["tap"]
        self.assertEqual((v["browser"], v["old_app"]), (True, False))


if __name__ == "__main__":
    unittest.main()
