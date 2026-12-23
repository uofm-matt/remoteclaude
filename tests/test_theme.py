"""The light/dark choice as it reaches the rendered pages: a forced theme has to beat the OS
setting, and the saved choice has to be applied in <head>, before the first paint."""

import os
import re
import shutil
import tempfile
import unittest
from collections import Counter
from html.parser import HTMLParser

import rc_config
import rc_page
import rc_share
from rc_templates import fill


class Ids(HTMLParser):
    """Every id in a page's markup, in order; script bodies are not markup."""

    def __init__(self, page: str) -> None:
        super().__init__()
        self.seen: list[str | None] = []
        self.feed(page)

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        self.seen += [value for name, value in attrs if name == "id"]


class ThemeTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        share = os.path.realpath(tempfile.mkdtemp())
        cls.addClassCleanup(shutil.rmtree, share, True)
        cls.addClassCleanup(setattr, rc_config, "SHARE", rc_config.SHARE)
        rc_config.SHARE = share
        cls.files = rc_share.share_page(share, "").decode()
        cls.launcher = fill(rc_page.PAGE, {"__HOST__": "h"}).decode()

    def test_both_pages_apply_the_saved_theme_in_head_before_the_style(self):
        for name, page in (("files", self.files), ("launcher", self.launcher)):
            with self.subTest(page=name):
                head = page.index("<script id=themejs>")
                self.assertIn(
                    "applyTheme(document.documentElement,loadTheme(localStorage))", page
                )
                self.assertLess(head, page.index("<style>"))
                self.assertLess(page.index("</script>", head), page.index("<body"))

    def test_a_forced_theme_beats_the_os_setting_and_auto_leaves_it_in_charge(self):
        for page in (self.files, self.launcher):
            self.assertIn(
                ":root[data-theme=light]{color-scheme:light;--bg:#eef1f5", page
            )
            self.assertIn(":root[data-theme=dark]{color-scheme:dark}", page)
            # the OS light palette applies only while no theme is forced
            self.assertRegex(
                page,
                r"@media \(prefers-color-scheme:light\)\{:root:not\(\[data-theme\]\)\{--bg:#eef1f5",
            )
            self.assertNotRegex(page, r"@media \(prefers-color-scheme:light\)\{:root\{")

    def test_the_forced_light_palette_is_the_os_light_palette(self):
        palettes = set(
            re.findall(
                r"\{(?:color-scheme:light;)?(--bg:#eef1f5[^}]*)\}", self.launcher
            )
        )
        self.assertEqual(len(palettes), 1)

    def test_no_page_uses_an_id_twice(self):
        # the head script and the slider were both id=theme, so $('#theme') found the script
        # and the slider did nothing
        for name, page in (("files", self.files), ("launcher", self.launcher)):
            with self.subTest(page=name):
                ids = Ids(page).seen
                self.assertGreater(len(ids), 3)
                self.assertEqual([i for i, n in Counter(ids).items() if n > 1], [])

    def test_the_launcher_has_a_three_position_slider_defaulting_to_auto(self):
        self.assertIn(
            "<input type=range id=theme min=0 max=2 step=1 value=1>", self.launcher
        )
        self.assertNotIn("id=theme min", self.files)

    def test_the_launcher_page_restyles_its_own_light_overrides_for_a_forced_theme(
        self,
    ):
        self.assertIn(":root[data-theme=light] .auth.bad{color:#dc2626}", self.launcher)
