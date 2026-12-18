import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
from plans import PlanError, Step, checked, local, matches, model_plan


class PlanTest(unittest.TestCase):
    def test_multiple_requested_tools(self):
        for prompt, has_file, expected in [
            (
                "分析这份 CSV，校验 SHA-256，并把统计报告保存为 Markdown",
                True,
                [
                    Step("analyze", "auto"),
                    Step("hash", "auto"),
                    Step("publish", "auto", (1, 2)),
                ],
            ),
            (
                "请 Linux 统计附件，Windows 计算哈希，Mac 保存报告",
                True,
                [
                    Step("analyze", "linux"),
                    Step("hash", "windows"),
                    Step("publish", "mac", (1, 2)),
                ],
            ),
            (
                "请检查 Windows 显卡，在 Linux 跑 CPU 基准测试，最后在 Mac 写一份简报",
                False,
                [
                    Step("system", "windows"),
                    Step("benchmark", "linux"),
                    Step("publish", "mac", (1, 2)),
                ],
            ),
            (
                "Linux 分析附件并校验 SHA256，Mac 汇总、Windows 复核报告",
                True,
                [
                    Step("analyze", "linux"),
                    Step("hash", "linux"),
                    Step("publish", "mac", (1, 2)),
                    Step("verify", "windows", (3,)),
                ],
            ),
            (
                "分析 CSV 并保存为 Markdown",
                True,
                [Step("analyze", "auto"), Step("publish", "auto", (1,))],
            ),
            (
                "检查有独立显卡的电脑，再让 Linux 跑分，再由本机生成报告",
                False,
                [
                    Step("system", "gpu"),
                    Step("benchmark", "linux", (1,)),
                    Step("publish", "mac", (1, 2)),
                ],
            ),
        ]:
            with self.subTest(prompt=prompt):
                self.assertEqual(local(prompt, has_file, "auto", "mac"), expected)

    def test_single_step_routes_unchanged(self):
        for prompt, has_file in [
            ("查看三台电脑的系统版本", False),
            ("计算 SHA-256", True),
            ("用一段话解释 GPU 如何工作", False),
            ("三台电脑巡检，生成一份硬件报告", False),
            ("记住：CSV 文件分析要附上摘要值和汇总", False),
            ("写一份周报", False),
            ("比较三个系统的优缺点", False),
            ("分析附件", True),
        ]:
            self.assertIsNone(local(prompt, has_file, "auto", "mac"))

    def test_selftest_defaults_to_all_or_selected(self):
        self.assertEqual(len(local("/selftest", False, "auto", "mac")), 4)
        self.assertEqual(
            local("/selftest", False, "windows", "mac"),
            [Step("selftest", "windows"), Step("publish", "windows", (1,))],
        )

    def test_expansion_joins_all_outputs(self):
        result = checked(
            [
                {"tool": "system", "target": "all"},
                {"tool": "benchmark", "depends": [1]},
                {"tool": "publish", "depends": [2]},
            ],
            False,
        )
        self.assertEqual(result[3].depends, (1, 2, 3))
        self.assertEqual(result[-1].depends, (1, 2, 3, 4))

    def test_reject_unknown_tools_files_unbounded_graphs_and_cycles(self):
        for raw in [
            [],
            None,
            [{}],
            [{"tool": "command", "text": "ignored"}],
            [{"tool": "system", "params": {}}],
            [{"tool": "system", "target": "server"}],
            [{"tool": "analyze"}],
            [{"tool": "system", "depends": [1]}],
            [{"tool": "system", "depends": [True]}],
            [{"tool": "system", "depends": [2]}, {"tool": "benchmark"}],
            [{"tool": "system"}] * 11,
            [{"tool": "hash", "target": {}}],
            [{"tool": "verify"}],
            [{"tool": "publish"}],
            [{"tool": "system"}, {"tool": "system"}],
            [{"tool": "system"}, {"tool": "publish"}, {"tool": "benchmark"}],
            [{"tool": "system"}, {"tool": "publish", "target": "all"}],
            [{"tool": "system"}, {"tool": "publish"}, {"tool": "publish"}],
        ]:
            with self.subTest(raw=raw), self.assertRaises(PlanError):
                model_plan({"steps": raw}, "auto")
        with self.assertRaises(PlanError):
            model_plan({"steps": [{"tool": "system"}], "hidden": "x"}, "auto")
        with self.assertRaises(PlanError):
            checked([{"tool": "system", "target": "linux"}], False, "mac")

    def test_explicit_order_is_not_treated_as_parallel(self):
        ordered = local(
            "先在 Windows 检查 GPU，然后让 Linux 跑基准，最后由 Mac 保存报告",
            False,
            "auto",
            "mac",
        )
        mixed = local(
            "Windows 检查 GPU，同时让 Linux 跑基准，最后由 Mac 保存报告",
            False,
            "auto",
            "mac",
        )
        self.assertEqual(ordered[1].depends, (1,))
        self.assertEqual(mixed[1].depends, ())
        self.assertEqual(ordered[2].depends, (1, 2))
        self.assertFalse(matches(ordered, mixed))
        self.assertTrue(matches(mixed, [mixed[1], mixed[0], mixed[2]]))
        ordered_file = local("先统计附件，再计算哈希，保存报告", True, "auto", "mac")
        self.assertEqual(ordered_file[1].depends, (1,))
