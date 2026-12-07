#!/usr/bin/env python3
"""Exercise published TLS ports with the packaged clients and a fresh Compose volume."""

import asyncio
from contextlib import asynccontextmanager
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parent.parent
HAND_LABEL = "compose-smoke-hand"
FACE_LABEL = "compose-smoke-face"
CA_PATH = "mind:/home/half-pi/.half-pi/run/gateway-ca.pem"


@asynccontextmanager
async def client(directory, kind, *arguments):
    process = await asyncio.create_subprocess_exec(
        directory / f"half-pi-{kind}", "--config", directory / f"{kind}.toml",
        *arguments, cwd=directory, env=dict(os.environ, HOME=str(directory)),
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
    )
    try:
        yield process
    finally:
        if process.returncode is None:
            process.send_signal(signal.SIGINT)
            try:
                await asyncio.wait_for(process.wait(), 5)
            except asyncio.TimeoutError:
                process.kill()
                await process.wait()


async def read_message(process):
    line = await asyncio.wait_for(process.stdout.readline(), 10)
    if not line:
        raise RuntimeError("client closed its output before returning the expected message")
    return json.loads(line)


async def face_command(face, kind, **parameters):
    request_id = secrets.token_hex(8)
    message = {"msg_id": secrets.token_hex(8), "type": f"face.{kind}",
               "payload": {"request_id": request_id, **parameters}}
    face.stdin.write((json.dumps(message) + "\n").encode())
    await face.stdin.drain()
    async with asyncio.timeout(10):
        while True:
            response = await read_message(face)
            body = response["payload"]
            if body.get("request_id") != request_id:
                continue
            if response["type"] == "face.accepted":
                continue
            if response["type"] != "face.result" or body["status"] != "succeeded":
                raise RuntimeError(f"{kind} failed: {body}")
            return body["data"]


async def exercise(directory, face_address, hand_address, conversation_id=None):
    ca_file = directory / "gateway-ca.pem"
    async with client(directory, "hand", "--server", f"grpcs://{hand_address}", "--ca-file", ca_file) as hand:
        ready = await read_message(hand)
        if ready.get("type") != "hand.ready" or ready.get("hand_id") != HAND_LABEL:
            raise RuntimeError(f"Hand registration failed: {ready}")
        async with client(directory, "face", "--server", f"https://{face_address}",
                          "--tls-ca-file", ca_file, "--mode", "headless") as face:
            if (await read_message(face)).get("type") != "registered":
                raise RuntimeError("Face registration failed")
            async with asyncio.timeout(10):
                while True:
                    hands = (await face_command(face, "hand.list"))["hands"]
                    if any(hand["hand_id"] == HAND_LABEL and hand["connected"] for hand in hands):
                        break
                    await asyncio.sleep(0.1)
            if conversation_id is None:
                result = await face_command(face, "conversation.create", name="Compose gateway smoke")
                return result["conversation"]["conversation_id"]
            conversations = (await face_command(face, "conversation.list"))["conversations"]
            if not any(item["conversation_id"] == conversation_id for item in conversations):
                raise RuntimeError("container recreation lost the persisted conversation")
            return conversation_id


def main():
    os.umask(0o077)
    project = f"half-pi-smoke-{secrets.token_hex(5)}"
    env = dict(os.environ, HALF_PI_FACE_PORT="0", HALF_PI_HAND_PORT="0",
               LLM_DEEPSEEK_API_KEY="compose-smoke-unused", LLM_ANTHROPIC_API_KEY="")

    def compose(*arguments, **options):
        return subprocess.run(
            ["docker", "compose", "-p", project, *arguments], cwd=ROOT, env=env,
            timeout=900, **options,
        )

    def published(port):
        address = compose("port", "mind", str(port), check=True, stdout=subprocess.PIPE).stdout.decode().strip()
        if not address.startswith("127.0.0.1:"):
            raise RuntimeError(f"unexpected published address: {address}")
        return address

    subprocess.run(["docker", "info", "--format", "{{.ServerVersion}}"], check=True, timeout=15)
    with tempfile.TemporaryDirectory(prefix="half-pi-compose-") as temporary:
        directory = Path(temporary)
        try:
            compose("up", "--build", "--wait", "--wait-timeout", "90", check=True)
            compose("cp", CA_PATH, directory / "gateway-ca.pem", check=True)
            for kind, label in (("hand", HAND_LABEL), ("face", FACE_LABEL)):
                executable = f"half-pi-{kind}"
                compose("cp", f"mind:/usr/local/bin/{executable}", directory / executable, check=True)
                extra = ("--profile", "operator") if kind == "face" else ()
                with (directory / f"{kind}.toml").open("wb") as config:
                    compose("exec", "-T", "mind", "half-pi-mind", kind, "add", label,
                            "--format", "toml", *extra, check=True, stdout=config)
            conversation_id = asyncio.run(exercise(directory, published(15707), published(15708)))
            compose("up", "--force-recreate", "--wait", "--wait-timeout", "90", check=True)
            compose("cp", CA_PATH, directory / "restarted-ca.pem", check=True)
            if (directory / "gateway-ca.pem").read_bytes() != (directory / "restarted-ca.pem").read_bytes():
                raise RuntimeError("container recreation changed the persisted TLS certificate")
            asyncio.run(exercise(directory, published(15707), published(15708), conversation_id))
        except Exception:
            compose("logs", "--no-color")
            raise
        finally:
            compose("down", "--volumes", "--remove-orphans", "--rmi", "local", check=True)
    print("Compose Face/Hand TLS and persistence checks passed", flush=True)


if __name__ == "__main__":
    main()
