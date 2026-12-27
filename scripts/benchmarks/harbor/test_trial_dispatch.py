"""Offline concurrency checks for a single Harbor trial's broker."""
import asyncio
import unittest

from aide_terminal_bench import HarborCommandBroker, PROTOCOL


class BrokerAdmissionTest(unittest.IsolatedAsyncioTestCase):
    async def test_close_cancels_open_clients_before_waiting(self):
        broker = HarborCommandBroker(None, "s", "fixture")
        port = await broker.start()
        reader, writer = await asyncio.open_connection("127.0.0.1", port)
        try:
            async def admitted():
                while not broker._clients:
                    await asyncio.sleep(0)
            await asyncio.wait_for(admitted(), 2)
            await asyncio.wait_for(broker.close(), 2)
            self.assertEqual(await reader.read(), b"")
            self.assertFalse(broker._clients)
        finally:
            writer.close()
            await writer.wait_closed()

    async def test_read_cap_and_exclusive_writer_order(self):
        for exclusive in ("write", "shell", "mcp", "future"):
            with self.subTest(exclusive=exclusive):
                broker = HarborCommandBroker(None, "s", "fixture", read_parallelism=2)
                entered = [asyncio.Event() for _ in range(4)]
                release = [asyncio.Event() for _ in range(4)]
                order = []

                async def run(payload):
                    index = payload["id"]
                    order.append(index)
                    entered[index].set()
                    await release[index].wait()

                broker._execute_bound = run
                async with asyncio.timeout(2), asyncio.TaskGroup() as group:
                    for i, op in enumerate(("read", "image", exclusive, "read")):
                        group.create_task(broker._dispatch({"op": op, "id": i}))
                    await entered[0].wait()
                    await entered[1].wait()
                    release[0].set()
                    await asyncio.sleep(0)
                    self.assertEqual(order, [0, 1])
                    release[1].set()
                    await entered[2].wait()
                    self.assertEqual(order, [0, 1, 2])
                    release[2].set()
                    await entered[3].wait()
                    release[3].set()
                    self.assertEqual(order, [0, 1, 2, 3])

    async def test_partial_writer_cancel_releases_slots(self):
        broker = HarborCommandBroker(None, "s", "fixture", read_parallelism=2)
        active = asyncio.Event()

        async def run(payload):
            if payload["op"] == "read":
                active.set()
                await asyncio.Event().wait()
            return "exclusive"

        broker._execute_bound = run
        async with asyncio.timeout(2), asyncio.TaskGroup() as group:
            held = group.create_task(broker._dispatch({"op": "read"}))
            await active.wait()
            pending = group.create_task(broker._dispatch({"op": "write"}))
            await asyncio.sleep(0)
            self.assertFalse(pending.done())
            pending.cancel()
            held.cancel()
            self.assertEqual(await broker._dispatch({"op": "shell"}), "exclusive")

    async def test_waiter_rechecks_revocation(self):
        for bad in (0, 11, True, 1.5):
            with self.assertRaises(ValueError):
                HarborCommandBroker(None, "s", "fixture", read_parallelism=bad)
        broker = HarborCommandBroker(None, "s", "fixture")
        broker.bind_run("r")
        async with broker._slots:
            pending = asyncio.create_task(broker._dispatch(
                {"op": "shell", "command": "pwd", "protocol": PROTOCOL,
                 "timeoutSec": 1, "runId": "r", "sessionId": "s"}))
            await asyncio.sleep(0)
            self.assertFalse(pending.done())
            await broker.close()
        with self.assertRaisesRegex(ValueError, "inactive bridge"):
            await asyncio.wait_for(pending, 1)


if __name__ == "__main__":
    unittest.main()
