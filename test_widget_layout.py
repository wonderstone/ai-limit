"""Layout regression tests for the menu bar quota dashboard."""

from __future__ import annotations

import datetime
import importlib.util
import locale
import pathlib
import sys
import types
import unittest
from unittest import mock


def _install_gui_stubs():
    """Stub the GUI modules so the menu bar module can be imported headlessly."""
    if "rumps" not in sys.modules:
        rumps = types.ModuleType("rumps")

        class _App:
            def __init__(self, *args, **kwargs):
                pass

        class _MenuItem:
            def __init__(self, title, callback=None):
                self.title = title

            def add(self, *_args):
                pass

        def _timer(_interval):
            def decorate(func):
                return func

            return decorate

        rumps.App = _App
        rumps.MenuItem = _MenuItem
        rumps.timer = _timer
        rumps.quit_application = lambda *_args: None
        sys.modules["rumps"] = rumps

    if "AppKit" not in sys.modules:
        sys.modules["AppKit"] = mock.MagicMock()


def _load_menubar_module():
    _install_gui_stubs()
    path = pathlib.Path(__file__).resolve().parent / "menubar" / "ai-limit-app.py"
    spec = importlib.util.spec_from_file_location("ai_limit_menubar", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


menubar = _load_menubar_module()
import usage  # noqa: E402  (imported after the GUI stubs are installed)


class ProviderVisibilityTests(unittest.TestCase):
    def test_gemini_and_grok_survive_a_full_dashboard(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en", "services": ["codex", "gemini", "grok"]}
        app._codex = app._gemini = None
        app._grok = {"left": 69, "window": "weekly"}
        codex = [{"name": f"Codex quota {i}", "pct": 90, "reset": None} for i in range(35)]
        gemini = [{"name": "Gemini weekly quota", "pct": 99}]
        with mock.patch.object(app, "_widget_codex_entries", return_value=codex), \
                mock.patch.object(app, "_widget_gemini_entries", return_value=gemini):
            rows = app._widget_detail_rows()

        values = {row["name"]: row["value"] for row in rows if row.get("kind") == "percent"}
        self.assertEqual(values["Gemini weekly quota"], "99%")
        self.assertEqual(values["Grok / Weekly"], "69%")
        self.assertEqual(values["Codex quota 34"], "90%")


class _Size:
    def __init__(self, width, height):
        self.width = width
        self.height = height


class _Bounds:
    def __init__(self, width, height):
        self.size = _Size(width, height)


class _Panel:
    def __init__(self, width=760, height=680):
        self._bounds = _Bounds(width, height)

    def contentView(self):
        return self

    def bounds(self):
        return self._bounds


class _Point:
    def __init__(self, x, y):
        self.x = x
        self.y = y


class _Frame:
    def __init__(self, x, y, width, height):
        self.origin = _Point(x, y)
        self.size = _Size(width, height)


class _ResizablePanel:
    def __init__(self, width=640, height=360):
        self._frame = _Frame(100, 100, width, height)

    def frame(self):
        return self._frame

    def setFrame_display_animate_(self, frame, _display, _animate):
        self._frame = frame


def _detail_rows():
    """A realistic six-service dashboard: sections plus rows with reset lines."""
    rows = []
    for section, row_names in (
        ("Claude", ["5h", "weekly"]),
        ("CodeX", ["Balance / Weekly"]),
        ("DeepSeek", ["CNY 16.36"]),
        ("Antigravity", ["Gemini / Weekly", "Gemini / 5h", "Claude+GPT / Weekly", "Claude+GPT / 5h"]),
        ("Gemini", ["当前用量", "每周限额"]),
        ("Copilot", ["Copilot / AI Credits"]),
    ):
        rows.append({"type": "section", "name": section, "color": "#ffffff"})
        for name in row_names:
            rows.append(
                {
                    "name": name,
                    "pct": 90,
                    "value": "90%",
                    # DeepSeek is the one balance row that carries no reset time.
                    "reset": None if name.startswith("CNY") else "10月01日 12:00",
                    "color": "#4ade80",
                    "disabled": False,
                }
            )
    return rows


def _make_app(details, alerts, cards):
    app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
    app._state = {"lang": "zh", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
    app._widget_panel = _Panel()
    app._widget_content = mock.MagicMock()
    app._widget_last_layout_size = None
    with mock.patch.object(menubar.AiLimitApp, "_widget_summary_cards", return_value=cards), \
            mock.patch.object(menubar.AiLimitApp, "_widget_alert_rows", return_value=alerts), \
            mock.patch.object(menubar.AiLimitApp, "_widget_detail_rows", return_value=details):
        yield_positions = _capture_draw_positions(app)
    return yield_positions


def _capture_draw_positions(app):
    positions = []

    def record(_self, *args, **_kwargs):
        # Every drawing helper takes (..., x, y, ...) with y as the 3rd arg.
        positions.append(args[2] if len(args) > 2 else 0)
        return mock.MagicMock()

    def record_box(_self, _x, y, *_args, **_kwargs):
        positions.append(y)
        return mock.MagicMock()

    def record_symbol(_self, _name, _x, y, *_args, **_kwargs):
        positions.append(y)
        return mock.MagicMock()

    def record_progress(_self, _x, y, *_args, **_kwargs):
        positions.append(y)
        return mock.MagicMock()

    def record_ring(_self, _x, y, *_args, **_kwargs):
        positions.append(y)
        return mock.MagicMock()

    with mock.patch.object(menubar.AiLimitApp, "_widget_add_label", record), \
            mock.patch.object(menubar.AiLimitApp, "_widget_add_box", record_box), \
            mock.patch.object(menubar.AiLimitApp, "_widget_add_symbol", record_symbol), \
            mock.patch.object(menubar.AiLimitApp, "_widget_add_progress", record_progress), \
            mock.patch.object(menubar.AiLimitApp, "_widget_add_ring", record_ring), \
            mock.patch.object(menubar.AiLimitApp, "_clear_widget_content", lambda _self: None):
        app._render_widget_dashboard()
    return positions


class DashboardLayoutTests(unittest.TestCase):
    def _render(self, details, alerts=(), cards=(), width=760, height=680):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
        app._widget_panel = _Panel(width=width, height=height)
        app._widget_content = mock.MagicMock()
        app._widget_last_layout_size = None
        with mock.patch.object(menubar.AiLimitApp, "_widget_summary_cards", return_value=list(cards)), \
                mock.patch.object(menubar.AiLimitApp, "_widget_alert_rows", return_value=list(alerts)), \
                mock.patch.object(menubar.AiLimitApp, "_widget_detail_rows", return_value=list(details)):
            return _capture_draw_positions(app)

    def test_nothing_is_drawn_below_the_document_view(self):
        alerts = [{
            "text": "Claude and GPT models / Weekly",
            "value": "0%",
            "bg": "#2a171a",
            "border": "#7f1d1d",
            "fg": "#fecdd3",
            "symbol": "exclamationmark.triangle.fill",
            "pct": 0,
        }]
        cards = [
            {
                "title": name,
                "symbol": "gauge",
                "accent": "#0f766e",
                "pct": 90,
                "value": "90%",
                "value_color": "#4ade80",
                "subtitle": "",
                "metrics": [{"label": "5h", "value": "90%", "pct": 90, "color": "#4ade80", "reset": None}],
                "reset_text": "本月 ↻ 10月01日 12:00",
                "bg": "#202124",
                "border": "#34343a",
            }
            for name in ("Claude", "CodeX", "Antigravity", "Gemini", "Copilot", "DeepSeek")
        ]

        positions = self._render(_detail_rows(), alerts, cards)

        self.assertTrue(positions, "dashboard drew nothing")
        self.assertGreaterEqual(
            min(positions),
            0,
            "dashboard drew content below the document view, so the last rows are invisible",
        )

    def test_layout_height_covers_every_row_advance(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        details = _detail_rows()
        consumed = (
            menubar.AiLimitApp._WIDGET_TOP_MARGIN
            + menubar.AiLimitApp._WIDGET_HEADER_ADVANCE
            + 3 * (menubar.AiLimitApp._WIDGET_CARD_HEIGHT + menubar.AiLimitApp._WIDGET_CARD_GAP)
            + menubar.AiLimitApp._WIDGET_CARD_BLOCK_EXTRA
            + menubar.AiLimitApp._WIDGET_DETAIL_HEADING_ADVANCE
            + sum(app._widget_detail_row_advance(row) for row in details)
        )

        self.assertGreaterEqual(
            app._widget_layout_height(3, menubar.AiLimitApp._WIDGET_CARD_HEIGHT, [], details),
            consumed,
        )

    def test_narrow_dashboard_uses_one_column_without_negative_positions(self):
        positions = self._render(_detail_rows(), width=390, height=680)

        self.assertTrue(positions, "narrow dashboard drew nothing")
        self.assertGreaterEqual(min(positions), 0)

    def test_service_columns_are_balanced_by_actual_block_height(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)

        _groups, heights = app._widget_detail_columns(_detail_rows(), 2)

        self.assertEqual(len(heights), 2)
        self.assertLessEqual(max(heights) - min(heights), 50)

    def test_balance_and_credit_rows_do_not_draw_percentage_rings(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
        app._codex = {"7d_left": 50, "credits": {"has_credits": True, "unlimited": False, "balance": 25}}
        app._claude = app._google = app._gemini = app._copilot = app._grok = None
        app._deepseek = {"primary": {"currency": "CNY", "total_balance": "16.36"}}
        app._widget_panel = _Panel(width=640, height=500)
        app._widget_content = mock.MagicMock()
        rings = []
        with mock.patch.object(menubar.AiLimitApp, "_widget_alert_rows", return_value=[]), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_label"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_box"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_ring", side_effect=lambda *args: rings.append(args)), \
                mock.patch.object(menubar.AiLimitApp, "_clear_widget_content", lambda _self: None):
            app._render_widget_dashboard()

        # Only the Codex weekly percentage draws a ring; its credit balance and
        # the DeepSeek currency balance are rendered as plain value rows.
        self.assertEqual(len(rings), 1)
        self.assertEqual(rings[0][-1], 50)

    def test_balance_and_credit_rows_are_not_low_percentage_alerts(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en", "global": "7d", "services": ["codex", "deepseek"], "widget": True}
        app._codex = {"7d_left": 50, "credits": {"has_credits": True, "unlimited": False, "balance": 25}}
        app._deepseek = {"primary": {"currency": "CNY", "total_balance": "16.36"}}
        app._claude = app._google = app._gemini = app._copilot = app._grok = None

        self.assertEqual(app._widget_alert_rows(), [])

    def test_alert_rows_include_provider_abbreviations(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        details = [
            {"type": "section", "name": "Antigravity", "color": "#fff"},
            {"name": "Claude + GPT · Weekly", "kind": "percent", "pct": 0, "value": "0%"},
            {"type": "section", "name": "Copilot", "color": "#fff"},
            {"name": "AI Credits", "kind": "percent", "pct": 10, "value": "10%"},
        ]
        with mock.patch.object(menubar.AiLimitApp, "_widget_detail_rows", return_value=details):
            alerts = app._widget_alert_rows()

        self.assertEqual([row["text"] for row in alerts], [
            "AG · Claude + GPT · Weekly",
            "CP · AI Credits",
        ])

    def test_document_height_is_natural_even_when_viewport_is_taller(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
        app._codex = {"credits": {"has_credits": True, "unlimited": False, "balance": "2625"}}
        app._widget_panel = _Panel(width=760, height=900)
        app._widget_content = mock.MagicMock()
        app._widget_last_layout_size = None
        rects = []

        def record_rect(x, y, width, height):
            rect = _Frame(x, y, width, height)
            rects.append(rect)
            return rect

        with mock.patch.object(menubar.AppKit, "NSMakeRect", side_effect=record_rect), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_label"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_box"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_symbol"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_add_ring"), \
                mock.patch.object(menubar.AiLimitApp, "_widget_detail_rows", return_value=_detail_rows()), \
                mock.patch.object(menubar.AiLimitApp, "_widget_alert_rows", return_value=[]), \
                mock.patch.object(menubar.AiLimitApp, "_clear_widget_content", lambda _self: None):
            app._render_widget_dashboard()

        document_height = app._widget_content.setFrame_.call_args.args[0].size.height
        self.assertLess(document_height, 900)
        self.assertEqual(document_height, rects[0].size.height)

    def test_panel_resize_preserves_top_and_right_anchors(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        panel = _ResizablePanel()
        app._widget_panel = panel
        with mock.patch.object(menubar.AppKit.NSScreen, "mainScreen", return_value=None), \
                mock.patch.object(menubar.AppKit, "NSMakeRect", side_effect=lambda x, y, w, h: _Frame(x, y, w, h)):
            app._widget_resize_panel(500)

        self.assertEqual(panel.frame().origin.x, 100)
        self.assertEqual(panel.frame().origin.y, -40)
        self.assertEqual(panel.frame().size.width, 640)
        self.assertEqual(panel.frame().size.height, 500)

    def test_resize_keeps_the_window_on_its_own_screen(self):
        class _Screen:
            def __init__(self, x, y, w, h):
                self._visible = _Frame(x, y, w, h)

            def visibleFrame(self):
                return self._visible

        laptop = _Screen(-1512, 0, 1512, 945)      # built-in display, left of the main one
        external = _Screen(0, 0, 2560, 1415)       # main (focused) display

        class _ScreenPanel(_ResizablePanel):
            def screen(self):
                return laptop

        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        panel = _ScreenPanel(width=640, height=600)
        panel._frame = _Frame(-1300, 200, 640, 600)
        app._widget_panel = panel
        with mock.patch.object(menubar.AppKit.NSScreen, "mainScreen", return_value=external), \
                mock.patch.object(menubar.AppKit, "NSMakeRect", side_effect=lambda x, y, w, h: _Frame(x, y, w, h)), \
                mock.patch.object(menubar.AiLimitApp, "_widget_frame_chrome_height", return_value=28):
            app._widget_resize_panel(400)
        self.assertEqual(panel.frame().origin.x, -1300)
        self.assertEqual(panel.frame().origin.y + panel.frame().size.height, 800)

    def test_dashboard_grows_with_alerts_until_current_screen_limit(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        screen = mock.Mock()
        screen.visibleFrame.return_value = _Frame(0, 0, 1400, 1050)
        app._widget_panel = mock.Mock()
        app._widget_panel.screen.return_value = screen
        self.assertEqual(app._widget_height_limit(), 1018)
        screen.visibleFrame.return_value = _Frame(0, 0, 1000, 720)
        self.assertEqual(app._widget_height_limit(), 688)

    def test_short_content_shrinks_below_old_minimum(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        panel = _ResizablePanel(height=600)
        app._widget_panel = panel
        with mock.patch.object(menubar.AppKit.NSScreen, "mainScreen", return_value=None), \
                mock.patch.object(menubar.AppKit, "NSMakeRect", side_effect=lambda x, y, w, h: _Frame(x, y, w, h)), \
                mock.patch.object(menubar.AiLimitApp, "_widget_frame_chrome_height", return_value=28):
            for natural_height in (276, 114, 500, 200):
                app._widget_resize_panel(natural_height)
                self.assertEqual(panel.frame().size.height, natural_height + 28)
                self.assertEqual(panel.frame().origin.y + panel.frame().size.height, 700)
            app._widget_resize_panel(1500)
            self.assertEqual(panel.frame().size.height, app._WIDGET_MAX_HEIGHT)

    def test_rows_with_a_reset_line_reserve_more_height(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        with_reset = {"name": "x", "reset": "10月01日 12:00"}
        without_reset = {"name": "x", "reset": None}

        self.assertEqual(
            app._widget_detail_row_advance(with_reset),
            app._widget_detail_row_advance(without_reset),
        )

    def test_wrapped_metadata_reserves_height_for_its_actual_column_width(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        row = {"kind": "metadata", "name": "Account / organization", "value": "Profile · " + "Organization name and id " * 4}

        narrow_advance = app._widget_detail_row_advance(row, detail_width=150)
        wide_advance = app._widget_detail_row_advance(row, detail_width=300)

        self.assertGreater(narrow_advance, wide_advance)
        self.assertGreater(wide_advance, menubar.AiLimitApp._WIDGET_QUOTA_ROW_ADVANCE)

    def test_natural_height_includes_wrapped_metadata_rows(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        details = [
            {"type": "section", "name": "Claude API", "color": "#fff"},
            {"kind": "metadata", "name": "Account / organization", "value": "Profile · " + "Organization name and id " * 4},
            {"kind": "metadata", "name": "Grant expires", "value": "2099-11-11 00:00 UTC"},
        ]

        natural_narrow = app._widget_layout_height(
            0, 62, [], details, detail_columns=1, detail_width=150
        )
        natural_wide = app._widget_layout_height(
            0, 62, [], details, detail_columns=1, detail_width=300
        )

        self.assertGreater(natural_narrow, natural_wide)

    def test_long_org_uuid_metadata_uses_measured_height_at_420_and_640(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        identity = (
            "Sample Researcher's Individual Org "
            "(7a4d1290-62bc-4f31-8b72-2fa6a9c4d805)"
        )
        row = {"kind": "metadata", "name": "Account / organization", "value": identity, "color": "#fff"}
        section = {"type": "section", "name": "Claude API", "color": "#fff"}

        for content_width, detail_width, columns in ((420, 384, 1), (640, 295, 2)):
            with self.subTest(width=content_width):
                app._state = {"lang": "en"}
                app._widget_panel = _Panel(width=content_width)
                app._widget_content = mock.MagicMock()
                app._widget_last_layout_size = None
                details = [section, row]
                rendered = []
                natural_heights = []

                def capture_label(_self, text, _x, _y, _w, height, **_kwargs):
                    if text == identity:
                        rendered.append(height)

                with mock.patch.object(menubar.AiLimitApp, "_widget_summary_cards", return_value=[]), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_alert_rows", return_value=[]), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_detail_rows", return_value=details), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_add_label", capture_label), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_add_box"), \
                        mock.patch.object(menubar.AiLimitApp, "_clear_widget_content"), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_resize_panel", new=lambda _self, height: natural_heights.append(height)), \
                        mock.patch.object(menubar.AiLimitApp, "_widget_keep_top_visible"):
                    app._render_widget_dashboard()

                row_height = app._widget_detail_row_height(row, detail_width)
                self.assertEqual(rendered, [row_height - 16])
                self.assertEqual(
                    natural_heights,
                    [app._widget_layout_height(
                        0,
                        app._WIDGET_CARD_HEIGHT,
                        [],
                        details,
                        alert_columns=columns,
                        detail_columns=columns,
                        detail_width=detail_width,
                        header_height=app._widget_header_height(content_width, None),
                    )],
                )
                self.assertGreaterEqual(
                    rendered[0],
                    app._widget_metadata_text_height(identity, detail_width - 8),
                )


class _TitledPanel(_ResizablePanel):
    """A panel whose frame carries a 28pt title bar above the content."""

    def frameRectForContentRect_(self, rect):
        return _Frame(rect.origin.x, rect.origin.y, rect.size.width, rect.size.height + 28)


class _Clip:
    def __init__(self, height, origin_y=0):
        self._bounds = _Frame(0, origin_y, 640, height)
        self.scrolled_to = None

    def bounds(self):
        return self._bounds

    def scrollToPoint_(self, point):
        self.scrolled_to = point


class _Scroll:
    def __init__(self, clip):
        self._clip = clip

    def contentView(self):
        return self._clip


class WidgetViewportTests(unittest.TestCase):
    def test_window_frame_reserves_the_title_bar_above_the_content(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        panel = _TitledPanel()
        app._widget_panel = panel
        with mock.patch.object(menubar.AppKit.NSScreen, "mainScreen", return_value=None), \
                mock.patch.object(menubar.AppKit, "NSMakeRect", side_effect=lambda x, y, w, h: _Frame(x, y, w, h)):
            app._widget_resize_panel(500)

        # 500pt of dashboard needs a 528pt window, or the header is clipped.
        self.assertEqual(panel.frame().size.height, 528)

    def test_tall_dashboard_opens_at_its_top_edge(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        clip = _Clip(height=600)
        app._widget_panel = mock.MagicMock(contentView=mock.MagicMock(return_value=_Scroll(clip)))
        with mock.patch.object(menubar.AppKit, "NSMakePoint", side_effect=_Point):
            app._widget_keep_top_visible(None, 900)

        # Non-flipped document: the top edge is visible at origin y = 900 - 600.
        self.assertEqual(clip.scrolled_to.y, 300)

    def test_refresh_keeps_the_users_distance_from_the_top(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        clip = _Clip(height=600, origin_y=200)  # scrolled 100pt down from the top of a 900pt page
        app._widget_panel = mock.MagicMock(contentView=mock.MagicMock(return_value=_Scroll(clip)))
        with mock.patch.object(menubar.AppKit, "NSMakePoint", side_effect=_Point):
            app._widget_keep_top_visible(900, 950)

        self.assertEqual(clip.scrolled_to.y, 250)


class CJKUnderPosixLocaleTests(unittest.TestCase):
    """The packaged app runs with LC_CTYPE=C.

    Under that locale strftime returns an empty string for any format holding
    non-ASCII characters, so ``f"{dt:%m月%d日}"`` renders as nothing inside the
    app while looking correct in a UTF-8 terminal. These tests pin the date
    formatters to that locale so the failure cannot come back unnoticed.
    """

    def setUp(self):
        self._saved = locale.setlocale(locale.LC_CTYPE)
        locale.setlocale(locale.LC_CTYPE, "C")

    def tearDown(self):
        locale.setlocale(locale.LC_CTYPE, self._saved)

    def test_strftime_with_cjk_is_indeed_broken_here(self):
        # Guards the premise of the tests below; if a future macOS/Python makes
        # this work, these tests would otherwise pass for the wrong reason.
        moment = datetime.datetime(2026, 10, 1, 12, 0)
        self.assertEqual(f"{moment:%H:%M}", "12:00")
        if f"{moment:%m月%d日}":
            self.skipTest("this runtime preserves CJK strftime text under the C locale")
        self.assertEqual(f"{moment:%m月%d日}", "")

    def test_copilot_reset_keeps_the_date(self):
        text = menubar._fmt_copilot_reset(datetime.datetime(2026, 10, 1, 12).astimezone().isoformat(), "zh")

        self.assertIn("10月01日", text)
        self.assertIn("12:00", text)

    def test_copilot_reset_english_keeps_the_date(self):
        text = menubar._fmt_copilot_reset(datetime.datetime(2026, 10, 1, 12).astimezone().isoformat(), "en")

        self.assertIn("Oct 1", text)
        self.assertIn("12:00", text)

    def test_copilot_reset_explains_why_the_date_is_next_month(self):
        # "本月" labels the allowance window while the date starts the next one,
        # so the countdown has to be there to make the pairing readable.
        moment = datetime.datetime(2026, 10, 1, 12, 0).astimezone()

        class _Now(datetime.datetime):
            @classmethod
            def now(cls, tz=None):
                value = cls(2026, 9, 16, 14, 0)
                return value.replace(tzinfo=tz) if tz else value

        with mock.patch.object(menubar.datetime, "datetime", _Now):
            zh = menubar._fmt_copilot_reset(moment.isoformat(), "zh")
            en = menubar._fmt_copilot_reset(moment.isoformat(), "en")

        self.assertEqual(zh, "10月01日 12:00 · 15 天后")
        self.assertEqual(en, "Oct 1 12:00 · in 15 days")

    def test_distant_reset_label_keeps_the_date(self):
        moment = datetime.datetime(2026, 10, 1, 12, 0).astimezone()

        class _Now(datetime.datetime):
            @classmethod
            def now(cls, tz=None):
                value = cls(2026, 9, 16, 14, 0)
                return value.replace(tzinfo=tz) if tz else value

        with mock.patch.object(menubar.datetime, "datetime", _Now):
            text = menubar._fmt_reset_dt(moment, "zh")

        self.assertIn("10月01日", text)

    def test_cli_distant_reset_label_keeps_the_date(self):
        moment = datetime.datetime(2026, 10, 1, 12, 0).astimezone()

        class _Now(datetime.datetime):
            @classmethod
            def now(cls, tz=None):
                value = cls(2026, 9, 16, 14, 0)
                return value.replace(tzinfo=tz) if tz else value

        with mock.patch.object(usage.datetime, "datetime", _Now), \
                mock.patch.object(usage, "LANG", "zh"):
            text = usage.fmt_reset_dt(moment)

        self.assertIn("10月01日", text)


class WidgetVersionAndDiagnosticsTests(unittest.TestCase):
    def test_header_renders_version_badge_at_narrow_and_wide_widths(self):
        expected = f"v{menubar.__version__} ({menubar.__build_version__})"
        for width in (420, 640):
            with self.subTest(width=width):
                app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
                app._state = {"lang": "zh", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
                app._widget_panel = _Panel(width=width, height=680)
                app._widget_content = mock.MagicMock()
                app._widget_last_layout_size = None
                labels = []
                with mock.patch.object(app, "_widget_detail_rows", return_value=[]), \
                        mock.patch.object(app, "_widget_alert_rows", return_value=[]), \
                        mock.patch.object(app, "_widget_resize_panel"), \
                        mock.patch.object(app, "_widget_keep_top_visible"), \
                        mock.patch.object(app, "_clear_widget_content"), \
                        mock.patch.object(
                            app,
                            "_widget_add_label",
                            side_effect=lambda text, x, y, w, h, **kw: labels.append((text, x, y, w, h, kw)),
                        ):
                    app._render_widget_dashboard()
                matches = [item for item in labels if item[0] == expected]
                self.assertEqual(len(matches), 1)
                _text, x, y, w, h, kw = matches[0]
                self.assertGreater(x, 0)
                self.assertGreaterEqual(y, 0)
                self.assertLessEqual(x + w, width)
                self.assertGreater(h, 0)
                self.assertEqual(kw.get("align"), "right")

    def test_gemini_read_errors_stay_visible_in_google_card(self):
        cases = (
            ({"error": "cannot read Chrome cookies: authorization denied"}, "无法访问浏览器钥匙串", "Browser keychain unavailable"),
            ({"error": "No Google cookies for gemini.google.com in Chrome"}, "无法读取 Gemini 登录状态", "Gemini sign-in unavailable"),
            ({"error": "temporary timeout"}, "额度暂时不可用", "Quota temporarily unavailable"),
        )
        for payload, zh_expected, en_expected in cases:
            for lang, expected in (("zh", zh_expected), ("en", en_expected)):
                with self.subTest(error=payload["error"], lang=lang):
                    app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
                    app._state = {"lang": lang, "services": ["google", "gemini"]}
                    app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
                    app._runninghub = app._copilot = app._grok = app._api_credits_v1 = None
                    app._google = None
                    app._gemini = dict(payload)
                    rows = app._widget_detail_rows()
                    grouped, _ = app._widget_detail_columns(rows, 1, 400)
                    blocks = [block for col in grouped for block in col]
                    self.assertEqual([b[0]["name"] for b in blocks], ["Google"])
                    self.assertIn("Gemini App", [r["name"] for r in blocks[0] if r.get("type") == "subsection"])
                    meta = [r for r in blocks[0] if r.get("kind") == "metadata"]
                    self.assertEqual(meta[0]["value"], expected)

    def test_google_api_credit_failure_codes_show_specific_reason(self):
        cases = (
            ("google_credit_cookie_unavailable", "无法读取 Google 浏览器 Cookie", "Google browser cookies unavailable"),
            ("google_platform_auth_unavailable", "无法读取 Google 登录或钥匙串", "Google sign-in or keychain unavailable"),
            ("google_platform_profile_unavailable", "无法访问绑定的 Chrome 配置", "Bound Chrome profile unavailable"),
        )
        for code, zh_expected, en_expected in cases:
            for lang, expected in (("zh", zh_expected), ("en", en_expected)):
                with self.subTest(code=code, lang=lang):
                    app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
                    app._state = {"lang": lang, "services": []}
                    app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
                    app._runninghub = app._google = app._gemini = app._copilot = app._grok = None
                    app._api_credits_v1 = {
                        "google": {
                            "status": "error",
                            "error_code": code,
                            "currency": "NZD",
                            "promotional_balance": None,
                            "purchased_balance": None,
                            "grants": [],
                        }
                    }
                    rows = app._widget_detail_rows()
                    freshness = [r for r in rows if r.get("kind") == "freshness"]
                    self.assertEqual(len(freshness), 1)
                    self.assertIn(expected, freshness[0]["value"])
                    credits = [r for r in rows if r.get("kind") == "credit"]
                    self.assertTrue(all(r["value"] in ("未知", "Unknown") for r in credits))

    def test_malformed_page_snapshot_timestamps_do_not_crash_widget_rows(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["grok"]}
        app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
        app._runninghub = app._google = app._gemini = app._copilot = None
        app._grok = {
            "left": 76,
            "used": 24,
            "window": "weekly",
            "page_observed_at": "not-a-timestamp",
            "reset": "bad-reset",
        }
        app._api_credits_v1 = {
            "openai": {
                "status": "ok",
                "currency": "USD",
                "total": 13.92,
                "page_snapshot": True,
                "observed_at": None,
            }
        }
        rows = app._widget_detail_rows()
        freshness_rows = [r for r in rows if r.get("kind") == "freshness"]
        self.assertEqual(len(freshness_rows), 2)
        self.assertIsNone(menubar._page_read_local_time("2026-11-28"))
        self.assertIsNone(menubar._page_read_local_time(None))

    def test_refresh_static_labels_updates_page_sync_and_version_items(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en"}
        for attr in (
            "_refresh_item", "_page_sync_item", "_import_page_item",
            "_codex_dash", "_claude_dash", "_claude_billing_dash", "_openai_billing_dash",
            "_deepseek_dash", "_venice_dash", "_runninghub_dash", "_cloudflare_dash",
            "_google_dash", "_gemini_dash", "_copilot_dash", "_grok_dash",
            "_about_repo", "_about_menu", "_about_ver", "_about_scope",
            "_about_surfaces", "_about_status", "_quit_item",
        ):
            setattr(app, attr, menubar.rumps.MenuItem("init"))
        with mock.patch.object(app, "_update_login_item_check"), mock.patch.object(app, "_update_widget_item"):
            app._refresh_static_labels()
        self.assertEqual(app._page_sync_item.title, "Sync website readings…")
        self.assertEqual(app._import_page_item.title, "Import copied website reading")
        self.assertIn(menubar.__build_version__, app._about_ver.title)

    def test_gj_routing_single_source_loader_badges_strip_and_dashboard_wiring(self):
        import json
        import pathlib
        import tempfile
        import time

        now_ts = time.time()
        sample_state = {
            "generated_ts": now_ts - 30.0,
            "stale_after_sec": 900,
            "resources": {
                "primary_dev": "google",
                "primary_dev_available": True,
                "delegate_ranking": ["grok", "claude", "copilot"],
                "self_budget": {
                    "google": {"mode": "normal"},
                    "grok": {"mode": "burn_more"},
                    "claude": {"mode": "lean"},
                    "codex": {"mode": "dispatch_only"},
                },
                "providers": [
                    {"provider": "google", "remaining_percent": 78.0, "hours_to_reset": 133.3, "surplus_percent": 2.1, "pace_advice": "on_pace", "tier_label": "subscription_paid"},
                    {"provider": "gemini", "remaining_percent": 94.0, "hours_to_reset": 64.7, "surplus_percent": 65.7, "pace_advice": "burn_first", "tier_label": "subscription_paid"},
                    {"provider": "claude", "remaining_percent": 25.0, "hours_to_reset": 48.5, "surplus_percent": 8.0, "pace_advice": "burn_first", "tier_label": "subscription_paid"},
                    {"provider": "codex", "remaining_percent": 0.0, "hours_to_reset": 115.5, "surplus_percent": -63.5, "pace_advice": "conserve", "tier_label": "subscription_paid"},
                    {"provider": "grok", "remaining_percent": 21.0, "hours_to_reset": 37.4, "surplus_percent": 11.7, "pace_advice": "burn_first", "tier_label": "subscription_paid"},
                    {"provider": "copilot", "remaining_percent": 97.0, "hours_to_reset": 423.5, "surplus_percent": -3.0, "pace_advice": "on_pace", "tier_label": "subscription_free_limited"},
                    {"provider": "runninghub", "remaining_percent": None, "hours_to_reset": None, "surplus_percent": None, "pace_advice": "unknown", "tier_label": "metered_credits"},
                    {"provider": "google_flow", "remaining_percent": None, "hours_to_reset": None, "surplus_percent": None, "pace_advice": "unknown", "tier_label": "metered_credits"},
                ],
            },
        }

        with tempfile.TemporaryDirectory() as tmp_dir:
            tmp_path = pathlib.Path(tmp_dir)
            state_file = tmp_path / "state.json"
            state_file.write_text(json.dumps(sample_state), encoding="utf-8")

            # 1. Fresh state loads cleanly; stale, missing, symlink, and oversized return None
            routing = menubar._load_gj_routing_state(state_file, now_ts=now_ts)
            self.assertIsNotNone(routing)
            self.assertIsNone(menubar._load_gj_routing_state(state_file, now_ts=now_ts + 2000))
            self.assertIsNone(menubar._load_gj_routing_state(tmp_path / "missing.json", now_ts=now_ts))

            sym = tmp_path / "sym.json"
            sym.symlink_to(state_file)
            self.assertIsNone(menubar._load_gj_routing_state(sym, now_ts=now_ts))

            big = tmp_path / "big.json"
            big.write_bytes(b" " * (menubar._GJ_OPS_STATE_MAX_BYTES + 16))
            self.assertIsNone(menubar._load_gj_routing_state(big, now_ts=now_ts))

        # 2. Badge formatting & colors: periodic pools vs metered credits (no forced surplus%)
        self.assertEqual(menubar._gj_provider_badge("google", routing, "zh"), ("主力 · +2.1% · 133h", "#86efac"))
        self.assertEqual(menubar._gj_provider_badge("gemini", routing, "zh"), ("+65.7% · 65h", "#86efac"))
        self.assertEqual(menubar._gj_provider_badge("claude", routing, "zh"), ("委派#2·省用 · +8.0% · 48h", "#fbbf24"))
        self.assertEqual(menubar._gj_provider_badge("codex", routing, "zh"), ("禁派 · -63.5% · 116h", "#fca5a5"))
        self.assertEqual(menubar._gj_provider_badge("grok", routing, "zh"), ("委派#1 · +11.7% · 37h", "#86efac"))
        self.assertEqual(menubar._gj_provider_badge("runninghub", routing, "zh"), ("按量积分", "#a1a1aa"))
        self.assertEqual(menubar._gj_provider_badge("google_flow", routing, "en"), ("Metered", "#a1a1aa"))

        strip = menubar._gj_routing_summary_strip(routing, "zh")
        self.assertIn("⚡ 主力 Google (+2.1%)", strip)
        self.assertIn("委派 Grok (+11.7%) > Claude (+8.0%)", strip)
        self.assertIn("禁派 Codex (-63.5%)", strip)

        # 3. Full dashboard wiring: top strip + card/subsection/section badges rendered with 0px card growth
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
        app._widget_panel = _Panel(width=760, height=900)
        app._widget_content = mock.MagicMock()
        app._claude = {"7d_left": 25, "7d_reset": None}
        app._codex = {"buckets": [{"display_name": "Weekly", "remaining_percent": 0}]}
        app._google = {"buckets": [{"display_name": "Gemini · Weekly", "remaining_percent": 78}]}
        app._gemini = {"subscription_status": "active", "available": True, "buckets": [{"display_name": "每周限额", "remaining_percent": 94}]}
        app._google_flow = {"balance_total": 5726, "subscription_credits": 5726, "reset_at": "2099-12-25T19:29:23Z"}
        app._grok = {"left": 21, "window": "weekly"}
        app._copilot = {"subscription_status": "free", "buckets": [{"display_name": "Chat", "remaining_percent": 97}]}
        app._runninghub = {"remain_points": 19000, "primary": {"balance": 4.35, "currency": "USD"}}
        app._deepseek = app._venice = app._cloudflare = app._api_credits_v1 = None

        app._gj_routing = None
        rows_without = app._widget_detail_rows()
        _, heights_without = app._widget_detail_columns(rows_without, 2, 340)

        app._gj_routing = routing
        rows_with = app._widget_detail_rows()
        blocks_with, heights_with = app._widget_detail_columns(rows_with, 2, 340)
        # Card heights MUST NOT increase (0px per card!)
        self.assertEqual(heights_with, heights_without)
        # Google badge sits on the Google card header (aligned with Claude/OpenAI),
        # while Antigravity stays plain and Gemini App / Google Flow stay on their subheaders.
        google_block = next(b for col in blocks_with for b in col if b and b[0].get("family") == "google")
        self.assertEqual(google_block[0].get("type"), "provider")
        self.assertEqual(google_block[0].get("badge"), "主力 · +2.1% · 133h")
        antigravity_sub = next(r for r in google_block if r.get("type") == "subsection" and r.get("name") == "Antigravity")
        self.assertNotIn("badge", antigravity_sub)
        gemini_sub = next(r for r in google_block if r.get("type") == "subsection" and r.get("name") == "Gemini App")
        self.assertEqual(gemini_sub.get("badge"), "+65.7% · 65h")
        flow_sub = next(r for r in google_block if r.get("type") == "subsection" and r.get("name") == "Google Flow")
        self.assertEqual(flow_sub.get("badge"), "按量积分")

        # Verify badges reached real rendered labels in _render_widget_dashboard
        rendered_labels = []
        with mock.patch.object(app, "_widget_add_label", lambda text, *a, **k: rendered_labels.append(text)), \
                mock.patch.object(app, "_widget_add_box"), \
                mock.patch.object(app, "_widget_add_ring"), \
                mock.patch.object(app, "_widget_add_symbol"), \
                mock.patch.object(app, "_clear_widget_content"), \
                mock.patch.object(app, "_widget_resize_panel"), \
                mock.patch.object(app, "_widget_keep_top_visible"):
            app._render_widget_dashboard()

        self.assertIn(strip, rendered_labels)
        self.assertIn("主力 · +2.1% · 133h", rendered_labels)
        self.assertIn("+65.7% · 65h", rendered_labels)
        self.assertIn("委派#2·省用 · +8.0% · 48h", rendered_labels)
        self.assertIn("禁派 · -63.5% · 116h", rendered_labels)
        self.assertIn("委派#1 · +11.7% · 37h", rendered_labels)
        self.assertIn("按量积分", rendered_labels)

        # 4. primary_dev_mode == "auto" shows auto→ in strip and 自动主力/Auto Primary in badge
        auto_routing = {**routing, "primary_dev_mode": "auto"}
        self.assertEqual(menubar._gj_provider_badge("google", auto_routing, "zh"), ("自动主力 · +2.1% · 133h", "#86efac"))
        self.assertEqual(menubar._gj_provider_badge("google", auto_routing, "en"), ("Auto Primary · +2.1% · 133h", "#86efac"))
        auto_lean = {**auto_routing, "self_budget": {**routing["self_budget"], "google": {"mode": "lean"}}}
        self.assertEqual(menubar._gj_provider_badge("google", auto_lean, "zh"), ("自动主力·省用 · +2.1% · 133h", "#fbbf24"))
        self.assertIn("⚡ 主力 auto→Google (+2.1%)", menubar._gj_routing_summary_strip(auto_routing, "zh"))
        self.assertIn("⚡ Primary auto→Google (+2.1%)", menubar._gj_routing_summary_strip(auto_routing, "en"))

        # 5. Stale _gj_routing is dropped automatically on render
        app._gj_routing = {**routing, "generated_ts": now_ts - 5000.0}
        self.assertIsNone(app._active_gj_routing())


if __name__ == "__main__":
    unittest.main()
