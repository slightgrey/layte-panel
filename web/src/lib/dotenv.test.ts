import { expect, it } from "vitest";
import { parseDotenv } from "./dotenv";

it("reads a .env file", () => {
  const { vars, problems } = parseDotenv(
    ['# comment', "", "A=1", 'export B="two words" # note', "C='it#s'", "URL=https://x.test/#top", "D=x # note", "EMPTY=", "not a line", "E==="].join("\r\n"),
  );
  expect(vars).toEqual({ A: "1", B: "two words", C: "it#s", URL: "https://x.test/#top", D: "x", EMPTY: "", E: "==" });
  expect(problems).toEqual([9]);
});
