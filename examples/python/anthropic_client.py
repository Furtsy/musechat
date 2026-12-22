"""Chat with Muse through the official Anthropic Python SDK.

Start the local server in another terminal and note the key it prints once:

    musechat serve

Then:

    pip install anthropic
    MUSE_API_KEY=<key> python examples/python/anthropic_client.py
"""
import os

import anthropic

client = anthropic.Anthropic(base_url="http://127.0.0.1:11435", api_key=os.environ["MUSE_API_KEY"])

message = client.messages.create(
    model="muse",
    max_tokens=1024,
    messages=[{"role": "user", "content": "Explain the Noise XX handshake in 3 bullets"}],
)
print(message.content[0].text)
