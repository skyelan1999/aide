#!/usr/bin/env python3
"""Focused unit tests for the host-side Aide memory budget policy."""

from __future__ import annotations

import importlib.util
from pathlib import Path
import unittest

MODULE_PATH = Path(__file__).with_name("memory-controller.py")
SPEC = importlib.util.spec_from_file_location("memory_controller", MODULE_PATH)
assert SPEC and SPEC.loader
memory_controller = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(memory_controller)


class MemoryControllerTests(unittest.TestCase):
    def test_parse_docker_sizes(self) -> None:
        self.assertEqual(memory_controller.parse_size("1.5GiB"), 1536 * memory_controller.MIB)
        self.assertEqual(memory_controller.parse_size("512MiB"), 512 * memory_controller.MIB)
        self.assertEqual(memory_controller.parse_size("100000000 bytes"), 100_000_000)
        self.assertEqual(
            memory_controller.parse_stats_memory("1.25GiB / 4GiB"),
            int(1.25 * 1024**3),
        )

    def test_ceiling_uses_lower_host_or_engine_total(self) -> None:
        self.assertEqual(
            memory_controller.memory_ceiling(16 * memory_controller.GIB, 6 * memory_controller.GIB),
            int(4.8 * memory_controller.GIB),
        )

    def test_initial_compose_limit_starts_small_and_stays_under_ceiling(self) -> None:
        limit = memory_controller.initial_limit(16 * memory_controller.GIB, 8 * memory_controller.GIB)
        self.assertEqual(limit, 2 * memory_controller.GIB)
        self.assertLessEqual(limit, memory_controller.memory_ceiling(16 * memory_controller.GIB, 8 * memory_controller.GIB))
        constrained = memory_controller.initial_limit(2 * memory_controller.GIB, 8 * memory_controller.GIB)
        self.assertEqual(constrained, int(1.6 * memory_controller.GIB) // memory_controller.MIB * memory_controller.MIB)

    def test_growth_adds_headroom_and_never_crosses_ceiling(self) -> None:
        current = 4 * memory_controller.GIB
        used = int(current * 0.75)
        limit = memory_controller.choose_limit(current, used, 6 * memory_controller.GIB, 0)
        self.assertIsNotNone(limit)
        assert limit is not None
        self.assertGreaterEqual(limit, used + memory_controller.RESERVE)
        self.assertLessEqual(limit, 6 * memory_controller.GIB)
        self.assertIsNone(memory_controller.choose_limit(current, used, current, 0))

    def test_idle_shrink_keeps_usage_headroom_and_hysteresis(self) -> None:
        current = 6 * memory_controller.GIB
        used = int(2.2 * memory_controller.GIB)
        self.assertIsNone(memory_controller.choose_limit(current, used, 8 * memory_controller.GIB, 599))
        limit = memory_controller.choose_limit(current, used, 8 * memory_controller.GIB, 600)
        self.assertIsNotNone(limit)
        assert limit is not None
        self.assertGreaterEqual(limit, used + memory_controller.STEP)
        self.assertLess(limit, current)

    def test_legacy_limit_above_ceiling_is_reduced_when_safe(self) -> None:
        current = 6 * memory_controller.GIB
        ceiling = int(4.8 * memory_controller.GIB)
        used = 3 * memory_controller.GIB
        limit = memory_controller.choose_limit(current, used, ceiling, 0)
        self.assertIsNotNone(limit)
        assert limit is not None
        self.assertLessEqual(limit, ceiling)
        self.assertGreaterEqual(limit, used + memory_controller.STEP)
        self.assertIsNone(memory_controller.choose_limit(current, ceiling, ceiling, 0))

    def test_no_shrink_while_usage_is_high_or_below_minimum(self) -> None:
        self.assertIsNone(memory_controller.choose_limit(6 * memory_controller.GIB, 3 * memory_controller.GIB, 8 * memory_controller.GIB, 900))
        self.assertIsNone(memory_controller.choose_limit(2 * memory_controller.GIB, 1 * memory_controller.GIB, 8 * memory_controller.GIB, 900))

    def test_resize_preserves_unlimited_swap(self) -> None:
        class RecordingController(memory_controller.DockerMemoryController):
            def __init__(self) -> None:
                super().__init__(Path("."), "docker", Path("unused.log"))
                self.commands: list[list[str]] = []

            def container_id(self) -> str:
                return "a" * 64

            def snapshot(self, container_id: str) -> tuple[int, int, int, int]:
                return 2 * memory_controller.GIB, int(1.6 * memory_controller.GIB), 6 * memory_controller.GIB, 2 * memory_controller.GIB

            def command(self, args: list[str], timeout: int = 10) -> str:
                self.commands.append(args)
                return ""

        controller = RecordingController()
        controller.reconcile()

        self.assertEqual(len(controller.commands), 1)
        self.assertEqual(controller.commands[0][:2], ["update", "--memory"])
        self.assertIn("--memory-swap", controller.commands[0])
        self.assertEqual(controller.commands[0][controller.commands[0].index("--memory-swap") + 1], "-1")

    def test_controller_process_match_accepts_space_in_install_path(self) -> None:
        script = Path("/Users/example/Aide Workstation/scripts/memory-controller.py")
        root = Path("/Users/example/Aide Workstation")
        command = f"/usr/bin/python3 {script} run --root {root} --docker /usr/local/bin/docker"
        self.assertTrue(memory_controller.process_command_matches(command, script, root))
        self.assertFalse(memory_controller.process_command_matches(command, script, Path("/other/root")))

    def test_compose_keeps_swap_unlimited_and_does_not_mount_docker_socket(self) -> None:
        root = Path(__file__).resolve().parents[1]
        for name in ("compose.yaml", "docker/compose.offline.yaml"):
            source = (root / name).read_text()
            self.assertIn("mem_limit: ${AIDE_MEMORY_LIMIT:-2g}", source)
            self.assertIn("memswap_limit: -1", source)
            self.assertNotIn("/var/run/docker.sock", source)


if __name__ == "__main__":
    unittest.main()
