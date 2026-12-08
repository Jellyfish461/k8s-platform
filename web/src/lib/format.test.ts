import { describe, expect, it } from "vitest";

import { formatDuration, formatNumber } from "@/lib/format";

describe("format helpers", () => {
  it("formats counts in zh-CN", () => {
    expect(formatNumber(18420)).toBe("18,420");
    expect(formatNumber(undefined)).toBe("—");
  });

  it("formats durations across units", () => {
    expect(formatDuration(842)).toBe("842 ms");
    expect(formatDuration(2014)).toBe("2.0 s");
    expect(formatDuration(125_000)).toBe("2.1 min");
  });
});
