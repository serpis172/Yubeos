import { describe, expect, it } from "vitest";
import { parseClients } from "./clients";

describe("parseClients", () => {
  it("accepts commas, semicolons and white space and drops duplicates and blanks", () => {
    expect(parseClients(" 192.168.1.0/24, 10.0.0.5;10.0.0.5\n fe80::1  ")).toEqual(["192.168.1.0/24", "10.0.0.5", "fe80::1"]);
    expect(parseClients("")).toEqual([]);
    expect(parseClients(" ,, ; ")).toEqual([]);
  });
});
