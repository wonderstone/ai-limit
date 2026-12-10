"""Related provider sections stay in one framed layout unit."""
import copy
import unittest
from unittest import mock
from test_widget_layout import menubar, _Panel


def sections():
    def header(name,family,order):
        return {'type':'section','name':name,'color':'#c4b5fd','family':family,
                'family_label':'Claude' if family=='claude' else 'OpenAI',
                'subsection_label':name,'subsection_order':order}
    row=lambda name:{'name':name,'kind':'credit','value':'$200.00','color':'#fff','reset':None,'pct':None}
    return [header('Subscription & cloud','claude',0),row('Cloud credits'),
            header('API credits','openai',1),row('OpenAI promotional'),
            {'type':'section','name':'Grok','color':'#fff'},row('Grok balance'),
            header('API credits','claude',1),row('Claude promotional'),
            header('Codex usage & credits','openai',0),row('Codex credits')]


class ProviderPanelTests(unittest.TestCase):
    def test_related_sections_are_atomic_and_ordered_without_mutation(self):
        rows=sections();before=copy.deepcopy(rows)
        blocks=menubar.AiLimitApp._widget_detail_blocks(rows)
        self.assertEqual(rows,before)
        self.assertEqual([b[0]['name'] for b in blocks],['Claude','OpenAI','Grok'])
        self.assertEqual([r['name'] for r in blocks[0] if r.get('type')=='subsection'],['Subscription & cloud','API credits'])
        self.assertEqual([r['name'] for r in blocks[1] if r.get('type')=='subsection'],['Codex usage & credits','API credits'])

    def test_google_card_groups_the_three_live_row_sources_in_order(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["google", "gemini"]}
        app._gemini = {}
        app._api_credits_v1 = {"google": {"status": "ok", "currency": "NZD", "promotional_balance": 18}}
        for width, cols in ((420, 1), (640, 2)):
            with self.subTest(width=width), mock.patch.object(
                app, "_widget_google_entries", return_value=[{"name": "Antigravity weekly", "pct": 95}]
            ), mock.patch.object(app, "_widget_gemini_entries", return_value=[{"name": "Gemini weekly", "pct": 99}]):
                grouped, _ = app._widget_detail_columns(app._widget_detail_rows(), cols, width // cols)
                blocks = [block for column in grouped for block in column]
                self.assertEqual([block[0]["name"] for block in blocks], ["Google"])
                self.assertEqual(
                    [row["name"] for row in blocks[0] if row.get("type") == "subsection"],
                    ["Antigravity", "Gemini App", "AI Studio · API 赠金"],
                )
                self.assertTrue(any(row.get("value") == "18.00 NZD" for row in blocks[0]))

    def test_google_card_uses_green_frame_border(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["google", "gemini"]}
        app._gemini = {}
        app._api_credits_v1 = {"google": {"status": "ok", "currency": "NZD", "promotional_balance": 142.4}}
        app._widget_panel = _Panel(width=640, height=900)
        app._widget_content = mock.MagicMock()
        boxes = []
        with mock.patch.object(app, "_widget_google_entries", return_value=[{"name": "Antigravity weekly", "pct": 95}]), \
                mock.patch.object(app, "_widget_gemini_entries", return_value=[]), \
                mock.patch.object(app, "_widget_alert_rows", return_value=[]), \
                mock.patch.object(app, "_widget_resize_panel"), \
                mock.patch.object(app, "_widget_keep_top_visible"), \
                mock.patch.object(app, "_clear_widget_content"), \
                mock.patch.object(app, "_widget_add_label", return_value=mock.MagicMock()), \
                mock.patch.object(app, "_widget_add_progress", return_value=mock.MagicMock()), \
                mock.patch.object(app, "_widget_add_ring", return_value=mock.MagicMock()), \
                mock.patch.object(app, "_widget_add_box", side_effect=lambda *args, **kw: boxes.append(kw)):
            app._render_widget_dashboard()
        borders = [kw.get("border") for kw in boxes if kw.get("border")]
        self.assertIn("#2f4538", borders)

    def test_provider_is_never_split_between_columns(self):
        app=menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        for count in (1,2):
            groups,heights=app._widget_detail_columns(sections(),count,290)
            family_blocks=[b for col in groups for b in col if b[0].get('type')=='provider']
            self.assertEqual(len(family_blocks),2)
            self.assertTrue(all(len([r for r in b if r.get('type')=='subsection'])==2 for b in family_blocks))
            self.assertTrue(all(h>0 for h in heights))

    def test_native_frame_contains_all_its_rows_at_both_widths(self):
        app=menubar.AiLimitApp.__new__(menubar.AiLimitApp);app._state={'lang':'en'}
        for width in (420,640):
            app._widget_panel=_Panel(width=width,height=900);app._widget_content=mock.MagicMock()
            labels=[];boxes=[]
            with mock.patch.object(app,'_widget_detail_rows',return_value=sections()), mock.patch.object(app,'_widget_alert_rows',return_value=[]), \
                 mock.patch.object(app,'_widget_resize_panel'),mock.patch.object(app,'_widget_keep_top_visible'),mock.patch.object(app,'_clear_widget_content'), \
                 mock.patch.object(app,'_widget_add_label',side_effect=lambda text,x,y,w,h,**kw:labels.append((text,x,y,w,h))), \
                 mock.patch.object(app,'_widget_add_box',side_effect=lambda x,y,w,h,*args,**kw:boxes.append((x,y,w,h,kw))):
                app._render_widget_dashboard()
            frames=[b for b in boxes if b[4].get('border')]
            self.assertEqual(len(frames),2)
            for names in [('Claude','Cloud credits','Claude promotional'),('OpenAI','OpenAI promotional','Codex credits')]:
                matching=[label for label in labels if label[0] in names]
                self.assertEqual(len(matching),3)
                self.assertTrue(any(all(x>=bx and y>=by and x+w<=bx+bw and y+h<=by+bh for _,x,y,w,h in matching) for bx,by,bw,bh,_ in frames))

    def test_google_card_pinned_top_left_with_claude_and_openai_stacked_right(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        def hdr(name, family, label, order=0):
            return {
                "type": "section", "name": name, "color": "#86efac",
                "family": family, "family_label": label,
                "subsection_label": name, "subsection_order": order,
            }
        row = lambda name: {"name": name, "kind": "credit", "value": "$10.00", "color": "#fff", "reset": None, "pct": None}
        details = [
            hdr("Subscription", "claude", "Claude", 0), row("weekly"),
            hdr("Codex", "openai", "OpenAI", 0), row("5h"),
            {"type": "section", "name": "DeepSeek", "color": "#67e8f9"}, row("API"),
            hdr("Antigravity", "google", "Google", 0), row("Gemini"),
            hdr("Gemini App", "google", "Google", 1), row("Weekly"),
            hdr("Google Flow", "google", "Google", 3), row("Flow"),
        ]
        cols2, _ = app._widget_detail_columns(details, 2, 300)
        self.assertEqual(cols2[0][0][0]["name"], "Google")
        self.assertEqual([b[0]["name"] for b in cols2[1][:2]], ["Claude", "OpenAI"])
        cols1, _ = app._widget_detail_columns(details, 1, 300)
        self.assertEqual([b[0]["name"] for b in cols1[0][:3]], ["Google", "Claude", "OpenAI"])


if __name__=='__main__':unittest.main()
