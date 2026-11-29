import json
import unittest
from pathlib import Path

import yaml
from jinja2 import Environment, StrictUndefined


class ExampleLoader(yaml.SafeLoader):
    pass


ExampleLoader.add_constructor("!secret", lambda loader, node: loader.construct_scalar(node))


class HAQuietExampleTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        example = Path(__file__).parent / "addon-hogpd/ha-quiet.example.yaml"
        cls.config = yaml.load(example.read_text(), Loader=ExampleLoader)
        cls.steps = cls.config["script"]["hogpd_prepare_start"]["sequence"]
        cls.jinja = Environment(undefined=StrictUndefined)

    def test_rest_contract_and_order(self):
        commands = self.config["rest_command"]
        self.assertEqual(
            commands["hogpd_quiet"],
            {
                "url": "http://127.0.0.1:8765/quiet",
                "method": "POST",
                "content_type": "application/json",
                "headers": {"X-Hogpd-Token": "hogpd_token"},
                "payload": '{"seconds":90}',
                "timeout": 5,
            },
        )
        self.assertEqual(json.loads(commands["hogpd_quiet"]["payload"]), {"seconds": 90})
        self.assertEqual(commands["hogpd_state"]["url"], "http://127.0.0.1:8765/state")
        self.assertEqual(commands["hogpd_state"]["method"], "GET")
        self.assertEqual(len(self.steps), 5)
        self.assertEqual(self.steps[0], {
            "action": "rest_command.hogpd_quiet", "response_variable": "hogpd_quiet",
        })
        self.assertEqual(self.steps[2], {"delay": {"seconds": 2}})
        self.assertEqual(self.steps[3], {
            "action": "rest_command.hogpd_state", "response_variable": "hogpd_state",
        })

    def check_guard(self, index, variable, good, bad):
        step = self.steps[index]
        template = self.jinja.from_string(step["if"])
        self.assertIs(step["then"][0]["error"], True)
        self.assertTrue(step["then"][0]["stop"])
        self.assertEqual(template.render({variable: good}), "False")
        for response in bad:
            with self.subTest(response=response):
                self.assertEqual(template.render({variable: response}), "True")

    def test_rejects_unsuccessful_quiet(self):
        self.check_guard(1, "hogpd_quiet",
                         {"status": 200, "content": {"ok": True}}, [
                             {"status": 401, "content": {"ok": False}},
                             {"status": 200, "content": {"ok": False}},
                             {"status": 200, "content": "not JSON"},
                             {"status": 200},
                             {},
                         ])

    def test_requires_active_window_and_confirmed_mgmt_withdrawal(self):
        good = {"advertising": False, "quiet_seconds": 88, "quiet_mgmt_withdrawal": "confirmed"}
        self.check_guard(4, "hogpd_state", {"status": 200, "content": good}, [
            {"status": 503},
            {"status": 200, "content": "not JSON"},
            {"status": 200, "content": {"advertising": False, "quiet_seconds": 88}},
            *({"status": 200, "content": {**good, field: value}} for field, value in [
                ("quiet_mgmt_withdrawal", "failed"),
                ("quiet_mgmt_withdrawal", "pending"),
                ("quiet_mgmt_withdrawal", "inactive"),
                ("quiet_mgmt_withdrawal", True),
                ("advertising", True),
                ("quiet_seconds", 0),
                ("quiet_seconds", "88"),
            ]),
            {"status": 200, "content": {"advertising": False, "quiet_mgmt_withdrawal": "confirmed"}},
            {"status": 200, "content": {"quiet_seconds": 88, "quiet_mgmt_withdrawal": "confirmed"}},
        ])

    def test_remote_example_has_all_original_buttons_and_safe_actions(self):
        remote_file = Path(__file__).parent / "addon-hogpd/ha-remote.example.yaml"
        remote_cfg = yaml.load(remote_file.read_text(), Loader=ExampleLoader)

        commands = remote_cfg["rest_command"]
        self.assertEqual(commands["hogpd_key"]["url"], "http://127.0.0.1:8765/key")
        self.assertEqual(commands["hogpd_key"]["method"], "POST")
        self.assertEqual(commands["hogpd_key"]["content_type"], "application/json")
        self.assertEqual(commands["hogpd_key"]["headers"], {"X-Hogpd-Token": "hogpd_token"})
        payload_tpl = self.jinja.from_string(commands["hogpd_key"]["payload"])
        for key in ("up", "down", "left", "right", "select", "menu", "volume_up", "volume_down"):
            self.assertEqual(json.loads(payload_tpl.render(key=key)), {"name": key})

        self.assertEqual(commands["hogpd_commission_start"]["url"], "http://127.0.0.1:8765/commission/start")
        self.assertEqual(commands["hogpd_commission_start"]["method"], "POST")
        commission_tpl = self.jinja.from_string(commands["hogpd_commission_start"]["payload"])
        self.assertEqual(
            json.loads(commission_tpl.render(pairing_method="adb", window_seconds=300)),
            {"pairing_method": "adb", "window_seconds": 300},
        )

        scripts = remote_cfg["script"]
        remote_script = scripts["proyector_mando"]
        options = remote_script["fields"]["boton"]["selector"]["select"]["options"]
        self.assertEqual(
            options,
            [
                "power_on",
                "power_off",
                "up",
                "down",
                "left",
                "right",
                "select",
                "back",
                "home",
                "menu",
                "volume_up",
                "volume_down",
            ],
        )

        section = remote_cfg["lovelace_section"]
        self.assertEqual(section["type"], "grid")
        grid_cards = section["cards"][2]["cards"]
        button_actions = {c["name"]: c["tap_action"]["data"]["variables"]["boton"] for c in grid_cards}
        self.assertEqual(
            set(button_actions.values()),
            set(options),
        )



if __name__ == "__main__":
    unittest.main()
