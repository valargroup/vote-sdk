import { describe, expect, it } from "vitest";
import { ballotsToZEC } from "./ballots";

describe("ballotsToZEC", () => {
  it("counts 0.125 ZEC per ballot in an Ironwood round", () => {
    expect(ballotsToZEC(80, {})).toBe("10.000 ZEC");
    expect(ballotsToZEC(80, { address_list_root: "" })).toBe("10.000 ZEC");
  });

  it("counts 0.01 ZEC per ballot in a Bonsai round", () => {
    expect(ballotsToZEC(849, { address_list_root: btoa("r".repeat(32)) })).toBe("8.490 ZEC");
  });
});
