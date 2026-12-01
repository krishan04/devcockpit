export interface MarkdownValidationResult {
  valid: boolean;
  errors: string[];
  warnings: string[];
}

const MAX_MARKDOWN_BYTES = 256 * 1024;

/**
 * Checks whether a link URL uses a safe scheme (http, https, mailto, file, or relative path).
 */
export function isSafeUrl(rawUrl: string): boolean {
  const trimmed = rawUrl.trim();
  if (!trimmed) return false;
  if (
    trimmed.startsWith("/") ||
    trimmed.startsWith("./") ||
    trimmed.startsWith("../") ||
    trimmed.startsWith("#")
  ) {
    return true;
  }
  const lower = trimmed.toLowerCase();
  if (
    lower.startsWith("http://") ||
    lower.startsWith("https://") ||
    lower.startsWith("mailto:") ||
    lower.startsWith("file://")
  ) {
    return true;
  }
  // Allow bare relative filenames without a scheme (no colon before first slash)
  const colonIdx = trimmed.indexOf(":");
  const slashIdx = trimmed.indexOf("/");
  if (colonIdx === -1 || (slashIdx !== -1 && slashIdx < colonIdx)) {
    return true;
  }
  return false;
}

/**
 * Validates a Markdown (.md) document before compilation.
 * Hard errors set `valid = false`; syntax/safety issues produce `warnings`.
 */
export function validateMarkdown(
  content: string,
  path?: string
): MarkdownValidationResult {
  const errors: string[] = [];
  const warnings: string[] = [];

  if (path !== undefined && path.trim() !== "") {
    if (!path.trim().toLowerCase().endsWith(".md")) {
      errors.push(`File "${path}" does not have a .md extension.`);
    }
  }

  if (typeof content !== "string" || content.trim().length === 0) {
    errors.push("Markdown content is empty.");
    return { valid: false, errors, warnings };
  }

  if (content.includes("\0")) {
    errors.push("Markdown content contains null bytes (possible binary file).");
  }

  if (content.length > MAX_MARKDOWN_BYTES) {
    errors.push(
      `Markdown content exceeds maximum supported size (${MAX_MARKDOWN_BYTES} bytes).`
    );
  }

  const lines = content.replace(/\r\n/g, "\n").split("\n");

  // Check for unclosed YAML frontmatter
  if (lines[0]?.trim() === "---") {
    let closedFrontmatter = false;
    for (let i = 1; i < lines.length; i++) {
      if (lines[i].trim() === "---") {
        closedFrontmatter = true;
        break;
      }
    }
    if (!closedFrontmatter) {
      warnings.push("Unclosed YAML frontmatter block (missing closing '---').");
    }
  }

  // Check for unclosed fenced code blocks
  let activeFence: string | null = null;
  for (const line of lines) {
    const fenceMatch = line.match(/^\s*(```+|~~~+)/);
    if (fenceMatch) {
      const marker = fenceMatch[1][0];
      if (!activeFence) {
        activeFence = marker;
      } else if (activeFence === marker) {
        activeFence = null;
      }
    }
  }
  if (activeFence) {
    warnings.push("Unclosed fenced code block detected.");
  }

  // Check for unsafe link schemes outside code fences
  const linkRegex = /\[[^\]]*\]\(([^)]+)\)/g;
  let unsafeLinkCount = 0;
  let match: RegExpExecArray | null;
  while ((match = linkRegex.exec(content)) !== null) {
    const target = match[1].trim().split(/\s+/)[0] || "";
    if (target && !isSafeUrl(target)) {
      unsafeLinkCount++;
    }
  }
  if (unsafeLinkCount > 0) {
    warnings.push(
      `Detected ${unsafeLinkCount} unsafe link(s) (e.g. javascript: or data:); they will be rendered as plain text.`
    );
  }

  return {
    valid: errors.length === 0,
    errors,
    warnings,
  };
}
