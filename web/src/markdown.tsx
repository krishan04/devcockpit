import React from "react";
import {
  isSafeUrl,
  validateMarkdown,
  type MarkdownValidationResult,
} from "./markdownValidator.ts";

export { validateMarkdown, type MarkdownValidationResult };

function parseInline(text: string, keyPrefix: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  // Order matters: inline code, links, bold, strikethrough, italic
  const tokenRegex =
    /(`[^`]+`|\[[^\]]+\]\([^)]+\)|\*\*[^*]+\*\*|__[^_]+__|~~[^~]+~~|\*[^*]+\*)/g;

  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let tokenIdx = 0;

  while ((match = tokenRegex.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }

    const token = match[0];
    const key = `${keyPrefix}-${tokenIdx++}`;

    if (token.startsWith("`") && token.endsWith("`")) {
      nodes.push(
        <code
          key={key}
          style={{
            background: "#21262d",
            padding: "2px 6px",
            borderRadius: 4,
            fontSize: "0.9em",
            fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
            color: "#e6edf3",
          }}
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith("[")) {
      const closeBracket = token.indexOf("]");
      const label = token.slice(1, closeBracket);
      const rawTarget = token.slice(closeBracket + 2, -1).trim();
      const url = rawTarget.split(/\s+/)[0] || "";
      if (isSafeUrl(url)) {
        nodes.push(
          <a
            key={key}
            href={url}
            target="_blank"
            rel="noopener noreferrer"
            style={{ color: "#58a6ff", textDecoration: "underline" }}
          >
            {label}
          </a>
        );
      } else {
        nodes.push(
          <span key={key} style={{ color: "#8b949e" }} title="Blocked unsafe URL">
            {label}
          </span>
        );
      }
    } else if (
      (token.startsWith("**") && token.endsWith("**")) ||
      (token.startsWith("__") && token.endsWith("__"))
    ) {
      nodes.push(
        <strong key={key} style={{ color: "#f0f6fc" }}>
          {parseInline(token.slice(2, -2), key)}
        </strong>
      );
    } else if (token.startsWith("~~") && token.endsWith("~~")) {
      nodes.push(
        <del key={key} style={{ color: "#8b949e" }}>
          {parseInline(token.slice(2, -2), key)}
        </del>
      );
    } else if (token.startsWith("*") && token.endsWith("*")) {
      nodes.push(
        <em key={key}>{parseInline(token.slice(1, -1), key)}</em>
      );
    }

    lastIndex = tokenRegex.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }

  return nodes;
}

const ALERT_STYLES: Record<
  string,
  { border: string; bg: string; labelColor: string }
> = {
  NOTE: { border: "#388bfd", bg: "rgba(56, 139, 253, 0.1)", labelColor: "#58a6ff" },
  TIP: { border: "#2ea043", bg: "rgba(46, 160, 67, 0.1)", labelColor: "#3fb950" },
  IMPORTANT: { border: "#a371f7", bg: "rgba(163, 113, 247, 0.1)", labelColor: "#bc8cff" },
  WARNING: { border: "#d29922", bg: "rgba(210, 153, 34, 0.1)", labelColor: "#e3b341" },
  CAUTION: { border: "#f85149", bg: "rgba(248, 81, 73, 0.1)", labelColor: "#ff7b72" },
};

function isTableSeparator(line: string): boolean {
  return /^\s*\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?\s*$/.test(line);
}

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, "").replace(/\|$/, "");
  return trimmed.split("|").map((c) => c.trim());
}

/**
 * Validates and compiles a Markdown (.md) string into React elements.
 * Returns null if validation fails with hard errors.
 */
export function compileMarkdown(
  content: string,
  path?: string
): React.ReactNode {
  const validation = validateMarkdown(content, path);
  if (!validation.valid) {
    return null;
  }

  const lines = content.replace(/\r\n/g, "\n").split("\n");
  let i = 0;

  // Skip closed YAML frontmatter
  if (lines[0]?.trim() === "---") {
    for (let j = 1; j < lines.length; j++) {
      if (lines[j].trim() === "---") {
        i = j + 1;
        break;
      }
    }
  }

  const elements: React.ReactNode[] = [];
  let blockKey = 0;

  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();

    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code block
    const fenceMatch = line.match(/^\s*(```+|~~~+)\s*(.*)$/);
    if (fenceMatch) {
      const fenceChar = fenceMatch[1][0];
      const lang = fenceMatch[2].trim();
      const codeLines: string[] = [];
      i++;
      while (i < lines.length) {
        if (lines[i].match(new RegExp(`^\\s*${fenceChar}{3,}\\s*$`))) {
          i++;
          break;
        }
        codeLines.push(lines[i]);
        i++;
      }
      elements.push(
        <div
          key={`b-${blockKey++}`}
          style={{
            margin: "12px 0",
            borderRadius: 6,
            border: "1px solid #30363d",
            background: "#161b22",
            overflow: "hidden",
          }}
        >
          {lang && (
            <div
              style={{
                padding: "4px 12px",
                fontSize: 11,
                color: "#8b949e",
                borderBottom: "1px solid #30363d",
                background: "#0d1117",
                fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
              }}
            >
              {lang}
            </div>
          )}
          <pre
            style={{
              margin: 0,
              padding: "12px 14px",
              overflowX: "auto",
              fontSize: 13,
              lineHeight: 1.5,
              fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
              color: "#e6edf3",
            }}
          >
            <code>{codeLines.join("\n")}</code>
          </pre>
        </div>
      );
      continue;
    }

    // Heading
    const headingMatch = line.match(/^(#{1,6})\s+(.+)$/);
    if (headingMatch) {
      const level = headingMatch[1].length;
      const text = headingMatch[2].trim();
      const sizes = [22, 18, 16, 15, 14, 13];
      const key = `b-${blockKey++}`;
      elements.push(
        React.createElement(
          `h${level}`,
          {
            key,
            style: {
              fontSize: sizes[level - 1],
              fontWeight: 600,
              color: level <= 2 ? "#f0f6fc" : "#e6edf3",
              margin: "18px 0 8px",
              paddingBottom: level <= 2 ? 4 : 0,
              borderBottom: level <= 2 ? "1px solid #21262d" : "none",
            },
          },
          parseInline(text, key)
        )
      );
      i++;
      continue;
    }

    // Horizontal rule
    if (/^\s*(---+|\*\*\*+|___+)\s*$/.test(line)) {
      elements.push(
        <hr
          key={`b-${blockKey++}`}
          style={{ border: "none", borderTop: "1px solid #30363d", margin: "16px 0" }}
        />
      );
      i++;
      continue;
    }

    // Blockquote / GitHub Alert
    if (trimmed.startsWith(">")) {
      const quoteLines: string[] = [];
      while (i < lines.length && lines[i].trim().startsWith(">")) {
        quoteLines.push(lines[i].trim().replace(/^>\s?/, ""));
        i++;
      }
      const key = `b-${blockKey++}`;
      const alertMatch = quoteLines[0]?.match(/^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]$/);
      const alertType = alertMatch ? alertMatch[1] : null;
      const alertStyle = alertType ? ALERT_STYLES[alertType] : null;
      const bodyLines = alertType ? quoteLines.slice(1) : quoteLines;

      elements.push(
        <blockquote
          key={key}
          style={{
            margin: "12px 0",
            padding: "8px 14px",
            borderLeft: `4px solid ${alertStyle ? alertStyle.border : "#30363d"}`,
            background: alertStyle ? alertStyle.bg : "rgba(110, 118, 129, 0.08)",
            borderRadius: "0 6px 6px 0",
            color: "#c9d1d9",
          }}
        >
          {alertType && alertStyle && (
            <div
              style={{
                fontWeight: 600,
                fontSize: 12,
                color: alertStyle.labelColor,
                marginBottom: 4,
              }}
            >
              {alertType}
            </div>
          )}
          {bodyLines.map((qLine, idx) => (
            <div key={`${key}-q-${idx}`} style={{ margin: "2px 0" }}>
              {parseInline(qLine, `${key}-q-${idx}`)}
            </div>
          ))}
        </blockquote>
      );
      continue;
    }

    // Table
    if (
      line.includes("|") &&
      i + 1 < lines.length &&
      isTableSeparator(lines[i + 1])
    ) {
      const headers = splitTableRow(line);
      i += 2; // skip header + separator
      const rows: string[][] = [];
      while (i < lines.length && lines[i].includes("|") && lines[i].trim() !== "") {
        rows.push(splitTableRow(lines[i]));
        i++;
      }
      const key = `b-${blockKey++}`;
      elements.push(
        <div key={key} style={{ overflowX: "auto", margin: "12px 0" }}>
          <table
            style={{
              width: "100%",
              borderCollapse: "collapse",
              fontSize: 13,
              border: "1px solid #30363d",
            }}
          >
            <thead>
              <tr style={{ background: "#161b22" }}>
                {headers.map((h, hIdx) => (
                  <th
                    key={`${key}-h-${hIdx}`}
                    style={{
                      padding: "6px 10px",
                      border: "1px solid #30363d",
                      textAlign: "left",
                      color: "#f0f6fc",
                    }}
                  >
                    {parseInline(h, `${key}-h-${hIdx}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, rIdx) => (
                <tr key={`${key}-r-${rIdx}`}>
                  {headers.map((_, cIdx) => (
                    <td
                      key={`${key}-r-${rIdx}-c-${cIdx}`}
                      style={{
                        padding: "6px 10px",
                        border: "1px solid #30363d",
                        color: "#c9d1d9",
                      }}
                    >
                      {parseInline(row[cIdx] ?? "", `${key}-r-${rIdx}-c-${cIdx}`)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
      continue;
    }

    // Unordered / Task list
    if (/^\s*[-*+]\s+/.test(line)) {
      const items: { checked: boolean | null; text: string }[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        const itemText = lines[i].replace(/^\s*[-*+]\s+/, "");
        const taskMatch = itemText.match(/^\[([ xX])\]\s+(.*)$/);
        if (taskMatch) {
          items.push({
            checked: taskMatch[1].toLowerCase() === "x",
            text: taskMatch[2],
          });
        } else {
          items.push({ checked: null, text: itemText });
        }
        i++;
      }
      const key = `b-${blockKey++}`;
      elements.push(
        <ul key={key} style={{ margin: "8px 0", paddingLeft: 22, lineHeight: 1.6 }}>
          {items.map((item, idx) => (
            <li
              key={`${key}-${idx}`}
              style={{
                listStyleType: item.checked === null ? "disc" : "none",
                marginLeft: item.checked === null ? 0 : -18,
              }}
            >
              {item.checked !== null && (
                <input
                  type="checkbox"
                  checked={item.checked}
                  readOnly
                  style={{ marginRight: 8, accentColor: "#2ea043" }}
                />
              )}
              {parseInline(item.text, `${key}-${idx}`)}
            </li>
          ))}
        </ul>
      );
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ""));
        i++;
      }
      const key = `b-${blockKey++}`;
      elements.push(
        <ol key={key} style={{ margin: "8px 0", paddingLeft: 22, lineHeight: 1.6 }}>
          {items.map((item, idx) => (
            <li key={`${key}-${idx}`}>{parseInline(item, `${key}-${idx}`)}</li>
          ))}
        </ol>
      );
      continue;
    }

    // Paragraph (collect contiguous non-special lines)
    const paraLines: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !/^\s*(```+|~~~+|#{1,6}\s+|>\s?|[-*+]\s+|\d+\.\s+|---+|\*\*\*+|___+)/.test(
        lines[i]
      )
    ) {
      paraLines.push(lines[i]);
      i++;
    }
    const key = `b-${blockKey++}`;
    elements.push(
      <p key={key} style={{ margin: "8px 0", lineHeight: 1.6, color: "#e6edf3" }}>
        {parseInline(paraLines.join(" "), key)}
      </p>
    );
  }

  return <div>{elements}</div>;
}
