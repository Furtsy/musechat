"""Chat with Muse through the official OpenAI Python SDK.

Start the local server in another terminal and note the key it prints once:

    musechat serve

Then:

    pip install openai
    MUSE_API_KEY=<key> python examples/python/openai_client.py
"""
import os

from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:11435/v1", api_key=os.environ["MUSE_API_KEY"])

reply = client.chat.completions.create(
    model="muse",
    messages=[{"role": "user", "content": "Explain the Noise XX handshake in 3 bullets"}],
)
print(reply.choices[0].message.content)

print("--- streaming")
for chunk in client.chat.completions.create(
    model="muse",
    stream=True,
    messages=[{"role": "user", "content": "Say hello in one short sentence"}],
):
    if chunk.choices and chunk.choices[0].delta.content:
        print(chunk.choices[0].delta.content, end="", flush=True)
print()
