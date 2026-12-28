"""Deterministic resolver for TestLiveEngineUDP. Run only in its private fixture."""

import socket


QUERY = bytes.fromhex("0100 0001 0000 0000 0000") + b"\x06engine\x04test\x00\x00\x01\x00\x01"
HEADER = bytes.fromhex("8180 0001 0001 0000 0000")
ANSWER = bytes.fromhex("c00c 0001 0001 0000003c 0004 c000027b")


def response(query):
    if query[2:] == QUERY:
        return query[:2] + HEADER + QUERY[10:] + ANSWER
    return None


def main():
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as resolver:
        resolver.bind(("0.0.0.0", 53535))
        while True:
            query, source = resolver.recvfrom(512)
            reply = response(query)
            if reply is not None:
                resolver.sendto(reply, source)


if __name__ == "__main__":
    main()
