"""Text preparation. Training and serving both call normalize(), so they cannot drift apart."""

from __future__ import annotations

import re
import unicodedata

# Characters that attackers use to hide words: zero width marks and direction controls.
_INVISIBLE = dict.fromkeys(
    [0x200B, 0x200C, 0x200D, 0x2060, 0xFEFF, 0x00AD, 0x202A, 0x202B, 0x202C, 0x202D, 0x202E, 0x2066, 0x2067, 0x2068, 0x2069]
)
# A few look-alike letters that NFKC does not fold. Not complete.
_HOMOGLYPHS = str.maketrans(
    {"а": "a", "е": "e", "о": "o", "р": "p", "с": "c", "х": "x", "і": "i", "ѕ": "s", "ԁ": "d", "ɡ": "g", "ο": "o", "ν": "v"}
)
_LEET = str.maketrans({"0": "o", "1": "i", "3": "e", "4": "a", "5": "s", "7": "t", "@": "a", "$": "s"})
_TAGS = re.compile(r"<[^>]{0,200}>")
_SPACED = re.compile(r"\b(?:[a-z] ){3,}[a-z]\b")
_WORD = re.compile(r"[a-z0-9@$]+")
_WS = re.compile(r"\s+")
MAX_CHARS = 20000


def _unspace(m: re.Match) -> str:
    return m.group(0).replace(" ", "")


def _unleet(m: re.Match) -> str:
    w = m.group(0)
    letters = sum(c.isalpha() for c in w)
    if letters >= 2 and letters > len(w) - letters and any(c in "01345 7@$" for c in w):
        return w.translate(_LEET)
    return w


def normalize(text: str) -> str:
    """Lower case, fold width and look-alike characters, drop invisible ones, undo simple spacing and leetspeak."""
    text = text[:MAX_CHARS]
    text = unicodedata.normalize("NFKC", text).translate(_INVISIBLE).translate(_HOMOGLYPHS).lower()
    text = _SPACED.sub(_unspace, text)
    # Leetspeak only inside words that are mostly letters, so ids, phone numbers and amounts stay as they are.
    text = _WORD.sub(_unleet, text)
    # Keep the words inside tags and comments: attacks hide there. Only the angle brackets go.
    text = _TAGS.sub(lambda m: " " + m.group(0)[1:-1] + " ", text)
    return _WS.sub(" ", text).strip()
