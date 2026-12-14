#!/usr/bin/env python3
"""
Script to copy generated Go documentation to the docs repository.

gomarkdoc writes the root package and the webhooks package into one Markdown
file. As one page that is too long to use, so this script splits it into the
pages below, by the source file each declaration comes from, and writes them to
api-reference/sdk/go/ in the docs repository.

Usage:
    python scripts/copy_docs.py <sdk_root> <docs_root>

Example:
    python scripts/copy_docs.py . ../fish-docs
    python scripts/copy_docs.py sdk docs  # In CI context
"""

import argparse
import re
from pathlib import Path

DOCS_PATH = "/api-reference/sdk/go"

# (file name, title, description), in the order of the navigation in docs.json.
PAGES = [
    ("client", "Client", "The Go client, text-to-speech, speech-to-text, voices and account"),
    ("agents", "Agents", "The Agent API services and their methods"),
    ("agent-types", "Agent types", "The parameters and results of the Agent API"),
    ("webhooks", "Webhooks", "Verify the requests Fish Audio sends to your server"),
    ("errors", "Errors", "The errors the Go SDK returns"),
]


# The groups of the Agent types page, in the order of the Agents API reference,
# with the name prefixes of their types. A type goes to the group of its longest
# matching prefix; a type no prefix matches goes to Shared.
TYPE_GROUPS = [
    ("Agents", ["Agent", "DependentAgent", "Versions", "Deployments"]),
    ("Templates", ["AgentTemplate", "AgentCreateTemplate", "Template"]),
    ("Sessions", ["AgentSession", "Sessions"]),
    ("Analysis", ["AgentAnalysis", "AgentSessionAnalysis"]),
    (
        "Tools",
        ["AgentTool", "AgentSystemTools", "AgentWebhook", "SystemTools", "Tool"],
    ),
    ("Transfers", ["AgentTransfer"]),
    ("Tests", ["AgentTest", "Test", "LLMTestJudge"]),
    ("Knowledge base", ["AgentKnowledge", "Knowledge"]),
    ("Background sounds", ["AgentBackgroundSound", "BackgroundSounds"]),
    ("LLM", ["AgentLLM", "AgentCustomLLM", "LLM"]),
    ("Voices", ["AgentVoiceConfig", "AgentVoicePatch", "AgentASR", "AgentTurnDetector"]),
    (
        "Phone numbers and calls",
        [
            "Phone",
            "SIP",
            "AgentKeypad",
            "AgentPressKeys",
            "PressKeys",
            "AgentOutbound",
            "AgentVoicemail",
        ],
    ),
    ("Integrations", ["AgentIntegration", "Integration", "WhatsApp"]),
    (
        "Webhooks",
        [
            "Webhook",
            "AgentWebhooks",
            "Call",
            "PhoneCallDialFinishedEvent",
            "InboundCall",
            "ConversationInit",
            "PostCall",
        ],
    ),
    ("Shared", []),
]


def type_group(name: str) -> str:
    """The group of a type on the Agent types page, by longest name prefix."""
    best, length = "Shared", 0
    for group, prefixes in TYPE_GROUPS:
        for prefix in prefixes:
            if name.startswith(prefix) and len(prefix) > length:
                best, length = group, len(prefix)
    return best


def grouped_types(sections: list[str]) -> list[str]:
    """
    The declarations of the Agent types page under one h2 per group.

    Each type goes one heading level down, under its group; its anchor stays as
    it is, so links to it keep working.
    """
    by_group: dict[str, list[str]] = {group: [] for group, _ in TYPE_GROUPS}
    for text in sections:
        name = re.match(r'<a id="([^"]+)"></a>', text).group(1)
        text = re.sub(r"^(#{2,5}) ", r"#\1 ", text, flags=re.M)
        by_group[type_group(name)].append(text)
    parts: list[str] = []
    for group, texts in by_group.items():
        if texts:
            parts.append(f"## {group}")
            parts.extend(texts)
    return parts

def page_of_file(name: str) -> str:
    """The page of a declaration of the root package, by its source file."""
    if name == "agents_types.go":
        return "agent-types"
    if name.startswith(("agents_", "agent_")) or name in (
        "batch_wait.go",
        "opt.go",
        "page.go",
        "page_iter.go",
    ):
        return "agents"
    if name == "errors.go":
        return "errors"
    return "client"


def declaration_files(package_dir: Path) -> dict[str, str]:
    """Map each exported top-level name of a package to its source file."""
    names: dict[str, str] = {}
    for path in sorted(package_dir.glob("*.go")):
        if path.name.endswith("_test.go"):
            continue
        text = path.read_text(encoding="utf-8")
        for m in re.finditer(r"^(?:type|func|const|var) ([A-Z]\w*)", text, re.M):
            names[m.group(1)] = path.name
        for block in re.finditer(r"^(?:type|const|var) \((.*?)^\)", text, re.M | re.S):
            for m in re.finditer(r"^\t([A-Z]\w*)\b", block.group(1), re.M):
                names[m.group(1)] = path.name
    return names


def clean(content: str) -> str:
    """Make gomarkdoc's Markdown valid MDX and drop what the pages do not need."""
    # HTML comments are not valid MDX.
    content = re.sub(r"<!--.*?-->", "", content, flags=re.DOTALL)
    # The Index lists every declaration again; the sidebar does that.
    content = re.sub(r"## Index\n.*?(?=\n## )", "", content, flags=re.DOTALL)
    # The Format method of a service only keeps the API key out of %v. Every
    # service has one, and it is not something to call.
    content = re.sub(
        r'<a name="\w+Service\.Format"></a>\n### func \\\(\w+Service\\\) Format\n.*?(?=\n<a name=|\n## |\Z)',
        "",
        content,
        flags=re.DOTALL,
    )
    # MarshalJSON, UnmarshalJSON and RawJSON are the same on every Agent API
    # type. As bold lines instead of headings they stay on the page, with
    # their anchors, but leave "On this page" to the types.
    content = demote_methods(content, ("MarshalJSON", "UnmarshalJSON", "RawJSON"))
    # Anchors as ids, the form the other reference pages use.
    content = re.sub(r'<a name="([^"]+)"></a>', r'<a id="\1"></a>', content)
    return tag_code_blocks(content)


def tag_code_blocks(content: str) -> str:
    """Tag code blocks that open without a language as Go.

    gomarkdoc writes the examples of doc comments as bare fences; every code
    block of this package is Go.
    """
    lines = content.split("\n")
    inside = False
    for i, line in enumerate(lines):
        if not line.startswith("```"):
            continue
        if not inside and line == "```":
            lines[i] = "```go"
        inside = not inside
    return "\n".join(lines)


def demote_methods(content: str, names: tuple[str, ...]) -> str:
    """Turn the method headings with these names into bold lines.

    A method is an h3, or an h4 once its type sits under a group heading.
    """
    return re.sub(
        r"^#{3,4} (func \\\(\\?\*?\w+\\\) (?:" + "|".join(names) + r"))$",
        r"**\1**",
        content,
        flags=re.M,
    )


def split_sections(body: str) -> tuple[str, list[tuple[str, str, str]]]:
    """
    Split a package's Markdown into its header and its declarations.

    Returns the header (title, import and package documentation) and a list of
    (name, block, text) in order: block is "Constants" or "Variables" for a
    constant or variable declaration and "" for a function or a type with its
    methods.
    """
    first = re.search(r"\n## (?:Constants|Variables|func |type )", body)
    if not first:
        return body, []
    header, rest = body[: first.start() + 1], body[first.start() + 1 :]
    sections: list[tuple[str, str, str]] = []
    top = r'\n(?=<a id="[^"]+"></a>\n## (?:func|type) |## Constants\n|## Variables\n)'
    for chunk in re.split(top, "\n" + rest):
        heading = re.match(r"## (Constants|Variables)\n", chunk)
        if heading:
            # One declaration after another, each starting with its anchor.
            for part in re.split(r'\n(?=<a id=")', chunk[heading.end() :]):
                m = re.match(r'\s*<a id="([^"]+)"></a>', part)
                if m:
                    sections.append((m.group(1), heading.group(1), part.strip("\n")))
            continue
        m = re.match(r'<a id="([^"]+)"></a>', chunk)
        if m:
            sections.append((m.group(1), "", chunk.strip("\n")))
    return header, sections


def link_targets(pages: dict[str, str]) -> dict[str, str]:
    """Map each anchor id to the page it is on."""
    where: dict[str, str] = {}
    for page, text in pages.items():
        for anchor in re.findall(r'<a id="([^"]+)"></a>', text):
            where.setdefault(anchor, page)
    return where


def fix_links(page: str, text: str, where: dict[str, str]) -> str:
    """Point an in-page link whose target is on another page at that page."""

    def target(m: re.Match) -> str:
        anchor = m.group(2)
        other = where.get(anchor)
        if other is None or other == page:
            return m.group(0)
        return f"{m.group(1)}{DOCS_PATH}/{other}#{anchor}{m.group(3)}"

    return re.sub(r"(\]\(<?)#([^)>\s]+)(>?\))", target, text)


def build_pages(content: str, root_names: dict[str, str]) -> dict[str, str]:
    """Split the cleaned gomarkdoc output into the text of each page."""
    root, _, webhooks = content.partition("\n# webhooks\n")
    root_header, sections = split_sections(root)
    import_line = re.search(r"```go\nimport .*?\n```\n", root_header).group(0)

    groups: dict[str, dict[str, list[str]]] = {
        name: {"Constants": [], "Variables": [], "": []} for name, _, _ in PAGES
    }
    for name, block, text in sections:
        if name not in root_names:
            print(f"Warning: no source file for {name}, put on the client page")
        groups[page_of_file(root_names.get(name, ""))][block].append(text)

    pages: dict[str, str] = {}
    for page, _, _ in PAGES:
        if page == "webhooks":
            pages[page] = "# webhooks\n" + webhooks
            continue
        head = root_header if page == "client" else f"# fishaudio\n\n{import_line}\n"
        parts = [head.strip("\n")]
        for block in ("Constants", "Variables"):
            if groups[page][block]:
                parts.append(f"## {block}")
                parts.extend(groups[page][block])
        if page == "agent-types":
            # Format and LogValue are on every Agent API type too; only on
            # this page do they leave "On this page". Elsewhere (Client.Format,
            # Page.LogValue) they stay headings, with their heading links.
            parts.extend(
                demote_methods(text, ("Format", "LogValue"))
                for text in grouped_types(groups[page][""])
            )
        else:
            parts.extend(groups[page][""])
        pages[page] = "\n\n".join(parts) + "\n"
    return pages


def copy_docs(sdk_root: Path, docs_root: Path) -> None:
    """Split the generated documentation into pages in the docs repository."""
    source_file = sdk_root / "build" / "docs" / "fishaudio.md"

    if not source_file.exists():
        print(f"Error: {source_file} does not exist. Run gomarkdoc first.")
        return

    dest_dir = docs_root / "api-reference" / "sdk" / "go"
    dest_dir.mkdir(parents=True, exist_ok=True)

    print(f"Reading {source_file}")
    content = clean(source_file.read_text(encoding="utf-8"))
    pages = build_pages(content, declaration_files(sdk_root))
    where = link_targets(pages)

    written = set()
    for page, title, description in PAGES:
        text = fix_links(page, pages[page], where)
        frontmatter = f'---\ntitle: "{title}"\ndescription: "{description}"\n---\n\n'
        dest_file = dest_dir / f"{page}.mdx"
        print(f"Writing to {dest_file}")
        dest_file.write_text(frontmatter + text, encoding="utf-8")
        written.add(dest_file.name)

    # The directory holds only generated pages: drop one that is no longer made
    # (the single api-reference.mdx of before).
    for stale in dest_dir.glob("*.mdx"):
        if stale.name not in written:
            print(f"Removing {stale}")
            stale.unlink()

    print("Documentation copy completed successfully!")


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Copy generated Go documentation to the docs repository"
    )
    parser.add_argument(
        "sdk_root",
        type=Path,
        help="Root directory of the fish-audio-go SDK",
    )
    parser.add_argument(
        "docs_root",
        type=Path,
        help="Root directory of the docs repository",
    )

    args = parser.parse_args()

    if not args.sdk_root.exists():
        parser.error(f"SDK root directory does not exist: {args.sdk_root}")

    if not args.docs_root.exists():
        parser.error(f"Docs root directory does not exist: {args.docs_root}")

    copy_docs(args.sdk_root, args.docs_root)


if __name__ == "__main__":
    main()
