import assert from "node:assert/strict";
import { isSafeUrl, validateMarkdown } from "../src/markdownValidator.ts";

// 1. Valid markdown passes cleanly
{
  const res = validateMarkdown("# Plan\n\n- [x] Done\n\n```ts\nconst x = 1;\n```\n", "plan.md");
  assert.equal(res.valid, true);
  assert.equal(res.errors.length, 0);
  assert.equal(res.warnings.length, 0);
}

// 2. Non-.md extension fails
{
  const res = validateMarkdown("# Not md", "plan.txt");
  assert.equal(res.valid, false);
  assert.ok(res.errors.some((e) => e.includes(".md")));
}

// 3. Empty content fails
{
  const res = validateMarkdown("   \n  ", "plan.md");
  assert.equal(res.valid, false);
}

// 4. Null byte fails
{
  const res = validateMarkdown("# Bad\0data", "plan.md");
  assert.equal(res.valid, false);
}

// 5. Unclosed code fence produces warning but remains valid
{
  const res = validateMarkdown("# Plan\n\n```ts\nconst x = 1;\n", "plan.md");
  assert.equal(res.valid, true);
  assert.ok(res.warnings.some((w) => w.includes("fenced code block")));
}

// 6. Unclosed YAML frontmatter produces warning
{
  const res = validateMarkdown("---\ntitle: Test\n# Heading\n", "plan.md");
  assert.equal(res.valid, true);
  assert.ok(res.warnings.some((w) => w.includes("frontmatter")));
}

// 7. Unsafe links produce warning and fail isSafeUrl
{
  assert.equal(isSafeUrl("https://example.com"), true);
  assert.equal(isSafeUrl("./docs/plan.md"), true);
  assert.equal(isSafeUrl("javascript:alert(1)"), false);
  assert.equal(isSafeUrl("data:text/html,<script>"), false);

  const res = validateMarkdown("[click](javascript:alert(1))", "plan.md");
  assert.equal(res.valid, true);
  assert.ok(res.warnings.some((w) => w.includes("unsafe link")));
}

console.log("markdownValidator tests passed!");
