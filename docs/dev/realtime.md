# Realtime TTS: text buffering and flush (cross-SDK rule)

This page states the rule every Fish Audio SDK follows for realtime text to speech (`/v1/tts/live`). The same page exists in each SDK repo and is kept in step by hand: change it in all of them together.

## What the server does

The client sends `start`, then `text` events, then `stop` (MessagePack). The server starts synthesizing once it has about 50 characters, and it holds the last sentence it received until more text, a `flush` event (`{"event": "flush"}`) or `stop` arrives. Without a flush, text that pauses (an LLM says "One moment." and then runs a tool) is not spoken until the pause ends.

## Explicit flush

The SDK accepts an explicit flush in the text stream. It is sent as the `flush` event, keeps its place among the text chunks, and is never sent as text.

| SDK        | Explicit flush     |
| ---------- | ------------------ |
| Python     | `FlushEvent()`     |
| TypeScript | `new FlushEvent()` |
| Go         | `fishaudio.Flush`  |

## Automatic flush

- The SDK keeps the end of the text sent since the last flush (the last 32 characters are enough).
- After a text chunk is sent, if that text ends a sentence, a pause of **300 ms** with nothing new in the text stream makes the SDK send one `flush` and clear the kept text. At most one flush per pause.
- A sentence ends with `! ? … 。 ！ ？ ．`, or with a `.` that does not directly follow an ASCII digit (so "3." does not end a sentence), optionally followed by closing quotes or brackets (`" ' ” ’ ) ] } 」 』 》`) and whitespace. As a regular expression on the kept text: `(?:[!?…。！？．]|(?:^|[^0-9])\.)["'”’)\]}」』》]*\s*$`.
- Any new chunk (text or explicit flush) cancels a pending automatic flush; an explicit flush also clears the kept text. Whitespace-only chunks count as text. The end of the text stream (`stop`) and the end of the session cancel it too.
- The flush is written by the same writer as the text, so the order of events is kept.
- It is a switch, on by default. The default is held in one constant in each SDK, so changing it is a one-line change.

| SDK        | Switch                                |
| ---------- | ------------------------------------- |
| Python     | `auto_flush`                          |
| TypeScript | `autoFlush`                           |
| Go         | `WebSocketOptions.AutoFlush` (`*bool`, nil = default) |
