"""The environment's end of an account network's way to the tools.

Programs in an account network (net-<id>) reach the tools as everywhere
else, at 127.0.0.1:<port>; but that loopback is the namespace's own. The
namespace's relay hands such connections to a Unix socket in the account's
route folder, which works across network namespaces, and this program,
running in the environment's own network, carries them to the tools' port
there. It ends with the shell that started it, as the relay does.

Usage: account-tools-forward.py <socket> <port>
"""

import asyncio
import os
import sys

SOCKET = sys.argv[1]
PORT = int(sys.argv[2])
PARENT = os.getppid()
slots = asyncio.Semaphore(64)


async def copy(source, destination):
    try:
        while data := await source.read(65536):
            destination.write(data)
            await destination.drain()
        destination.write_eof()
    except OSError:
        pass


async def handle(reader, writer):
    remote = None
    try:
        if slots.locked():
            return
        async with slots:
            incoming, remote = await asyncio.open_connection("127.0.0.1", PORT)
            await asyncio.gather(copy(reader, remote), copy(incoming, writer))
    except OSError:
        pass
    finally:
        if remote:
            remote.close()
        writer.close()


async def main():
    try:
        os.unlink(SOCKET)
    except FileNotFoundError:
        pass
    # Only the user the relay runs as may connect.
    old = os.umask(0o177)
    server = await asyncio.start_unix_server(handle, SOCKET)
    os.umask(old)
    while os.getppid() == PARENT:
        await asyncio.sleep(5)
    server.close()
    try:
        os.unlink(SOCKET)
    except FileNotFoundError:
        pass


asyncio.run(main())
