import type { ChainRound } from "../api/chain";

const ZATOSHIS_PER_BALLOT = 12_500_000;
const ZATOSHIS_PER_BONSAI_BALLOT = 1_000_000;

/** Ballots in ZEC. A round with a Bonsai address list has smaller ballots. */
export function ballotsToZEC(
  ballots: number,
  round: Pick<ChainRound, "address_list_root">,
): string {
  const zatoshisPerBallot = round.address_list_root ? ZATOSHIS_PER_BONSAI_BALLOT : ZATOSHIS_PER_BALLOT;
  return `${((ballots * zatoshisPerBallot) / 1e8).toFixed(3)} ZEC`;
}
