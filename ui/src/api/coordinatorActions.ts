import type { CoordinatorAction } from "./chain";

export interface CoordinatorActionDetail {
  label: string;
  value: string;
  mono?: boolean;
}

export interface CoordinatorActionDescription {
  canApprove: boolean;
  rows: CoordinatorActionDetail[];
  json: {
    type_url: string;
    value: Record<string, unknown> | string;
  };
  jsonDecoded: boolean;
  error?: string;
}

interface DecodedCoordinatorActionPayload {
  rows: CoordinatorActionDetail[];
  value: Record<string, unknown>;
}

interface ProtoField {
  number: number;
  wireType: number;
}

interface DecodedProposal {
  id: number;
  title: string;
  description: string;
  options: Array<{ index: number; label: string; description: string }>;
  zipNumber: string;
  forumURL: string;
}

const textDecoder = new TextDecoder();

class ProtoReader {
  private readonly bytes: Uint8Array;
  private offset = 0;

  constructor(bytes: Uint8Array) {
    this.bytes = bytes;
  }

  eof(): boolean {
    return this.offset >= this.bytes.length;
  }

  readField(): ProtoField | null {
    if (this.eof()) return null;
    const key = this.readVarint();
    return { number: Math.floor(key / 8), wireType: key & 7 };
  }

  readVarint(): number {
    const value = this.readVarintBigInt();
    if (value > BigInt(Number.MAX_SAFE_INTEGER)) {
      throw new Error("varint exceeds JavaScript's safe integer range");
    }
    return Number(value);
  }

  // Return decimal text so 64-bit protobuf values remain exact in JSON.
  readUint64(): string {
    return this.readVarintBigInt().toString();
  }

  // Protobuf int64 uses the same varint bytes interpreted as signed two's complement.
  readInt64(): string {
    return BigInt.asIntN(64, this.readVarintBigInt()).toString();
  }

  private readVarintBigInt(): bigint {
    let result = 0n;
    for (let shift = 0n; shift <= 63n && this.offset < this.bytes.length; shift += 7n) {
      const b = this.bytes[this.offset++];
      if (shift === 63n && (b & 0xfe) !== 0) break;
      result |= BigInt(b & 0x7f) << shift;
      if ((b & 0x80) === 0) return result;
    }
    throw new Error("invalid varint");
  }

  readBytes(): Uint8Array {
    const length = this.readVarint();
    const end = this.offset + length;
    if (length < 0 || end > this.bytes.length) {
      throw new Error("invalid length-delimited field");
    }
    const out = this.bytes.slice(this.offset, end);
    this.offset = end;
    return out;
  }

  readString(): string {
    return textDecoder.decode(this.readBytes());
  }

  skip(wireType: number) {
    switch (wireType) {
      case 0:
        this.readVarintBigInt();
        return;
      case 1:
        this.offset += 8;
        break;
      case 2:
        this.readBytes();
        return;
      case 5:
        this.offset += 4;
        break;
      default:
        throw new Error(`unsupported wire type ${wireType}`);
    }
    if (this.offset > this.bytes.length) {
      throw new Error("field extends past payload");
    }
  }
}

function base64ToBytes(value: string): Uint8Array {
  const raw = atob(value);
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i += 1) {
    out[i] = raw.charCodeAt(i);
  }
  return out;
}

function bytesToHex(bytes: Uint8Array): string {
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

function expectWire(field: ProtoField, expected: number, name: string) {
  if (field.wireType !== expected) {
    throw new Error(`${name} has wire type ${field.wireType}, expected ${expected}`);
  }
}

function detail(label: string, value: string | number | boolean | undefined, mono = false): CoordinatorActionDetail {
  const rendered = value === undefined || value === "" ? "(empty)" : String(value);
  return { label, value: rendered, mono };
}

function payloadTypeName(typeURL: string): string {
  const withoutPrefix = typeURL.replace(/^\//, "");
  const slash = withoutPrefix.lastIndexOf("/");
  return slash >= 0 ? withoutPrefix.slice(slash + 1) : withoutPrefix;
}

function formatUnix(seconds: string): string {
  if (seconds === "0") return "(empty)";
  const value = Number(seconds);
  if (!Number.isSafeInteger(value)) return seconds;
  const date = new Date(value * 1000);
  if (Number.isNaN(date.getTime())) return seconds;
  return `${seconds} (${date.toLocaleString()})`;
}

function decodeUpdateVoteManagers(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  const managers: string[] = [];
  let threshold = 1;
  let minCeremonyValidators = 1;
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 2, "creator");
        creator = reader.readString();
        break;
      case 2:
        expectWire(field, 2, "new_vote_managers");
        managers.push(reader.readString());
        break;
      case 3:
        expectWire(field, 0, "new_threshold");
        threshold = reader.readVarint();
        break;
      case 4:
        expectWire(field, 0, "new_min_ceremony_validators");
        minCeremonyValidators = reader.readVarint();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return {
    rows: [
      detail("Creator", creator, true),
      detail("New threshold", threshold),
      detail("New min ceremony validators", minCeremonyValidators || 1),
      detail("New managers", managers.join("\n"), true),
    ],
    value: {
      creator,
      new_vote_managers: managers,
      new_threshold: threshold,
      new_min_ceremony_validators: minCeremonyValidators || 1,
    },
  };
}

function decodeScheduleUpgrade(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  let name = "";
  let height = "0";
  let info = "";
  let replaceExisting = false;
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 2, "creator");
        creator = reader.readString();
        break;
      case 2:
        expectWire(field, 2, "name");
        name = reader.readString();
        break;
      case 3:
        expectWire(field, 0, "height");
        height = reader.readInt64();
        break;
      case 4:
        expectWire(field, 2, "info");
        info = reader.readString();
        break;
      case 5:
        expectWire(field, 0, "replace_existing");
        replaceExisting = reader.readVarint() !== 0;
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return {
    rows: [
      detail("Creator", creator, true),
      detail("Upgrade name", name),
      detail("Height", height),
      detail("Replace existing", replaceExisting ? "yes" : "no"),
      detail("Info", info),
    ],
    value: {
      creator,
      name,
      height,
      info,
      replace_existing: replaceExisting,
    },
  };
}

function decodeCancelUpgrade(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    if (field.number === 1) {
      expectWire(field, 2, "creator");
      creator = reader.readString();
    } else {
      reader.skip(field.wireType);
    }
  }
  return {
    rows: [detail("Creator", creator, true), detail("Action", "Cancel scheduled upgrade")],
    value: { creator },
  };
}

function decodeSetEndorser(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  let endorserID = "";
  let address = "";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 2, "creator");
        creator = reader.readString();
        break;
      case 2:
        expectWire(field, 2, "endorser_id");
        endorserID = reader.readString();
        break;
      case 3:
        expectWire(field, 2, "address");
        address = reader.readString();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return {
    rows: [
      detail("Creator", creator, true),
      detail("Endorser ID", endorserID),
      detail("Address", address || "(clear mapping)", true),
    ],
    value: {
      creator,
      endorser_id: endorserID,
      address,
    },
  };
}

function decodeAuthorizedSend(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  let to = "";
  let amount = "";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 2, "creator");
        creator = reader.readString();
        break;
      case 2:
        expectWire(field, 2, "to_address");
        to = reader.readString();
        break;
      case 3:
        expectWire(field, 2, "amount");
        amount = reader.readString();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return {
    rows: [
      detail("Creator", creator, true),
      detail("Funding source", "vote_funding"),
      detail("To", to, true),
      detail("Amount", amount ? `${amount} usvote` : ""),
    ],
    value: {
      creator,
      to_address: to,
      amount,
    },
  };
}

function decodeVoteOption(bytes: Uint8Array): { index: number; label: string; description: string } {
  const reader = new ProtoReader(bytes);
  let index = 0;
  let label = "";
  let description = "";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 0, "option.index");
        index = reader.readVarint();
        break;
      case 2:
        expectWire(field, 2, "option.label");
        label = reader.readString();
        break;
      case 3:
        expectWire(field, 2, "option.description");
        description = reader.readString();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return { index, label, description };
}

function decodeProposal(bytes: Uint8Array): DecodedProposal {
  const reader = new ProtoReader(bytes);
  let id = 0;
  let title = "";
  let description = "";
  const options: Array<{ index: number; label: string; description: string }> = [];
  let zipNumber = "";
  let forumURL = "";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 0, "proposal.id");
        id = reader.readVarint();
        break;
      case 2:
        expectWire(field, 2, "proposal.title");
        title = reader.readString();
        break;
      case 3:
        expectWire(field, 2, "proposal.description");
        description = reader.readString();
        break;
      case 4:
        expectWire(field, 2, "proposal.options");
        options.push(decodeVoteOption(reader.readBytes()));
        break;
      case 5:
        expectWire(field, 2, "proposal.zip_number");
        zipNumber = reader.readString();
        break;
      case 6:
        expectWire(field, 2, "proposal.forum_url");
        forumURL = reader.readString();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return { id, title, description, options, zipNumber, forumURL };
}

function describeProposals(proposals: DecodedProposal[]): string {
  if (proposals.length === 0) return "(empty)";
  return proposals.map((p) => {
    const options = p.options
      .map((o) => `${o.index}: ${o.label}${o.description ? ` (${o.description})` : ""}`)
      .join(", ");
    return [
      `${p.id}: ${p.title || "(untitled)"}`,
      p.description ? `description: ${p.description}` : "",
      p.zipNumber ? `ZIP: ${p.zipNumber}` : "",
      p.forumURL ? `forum: ${p.forumURL}` : "",
      options ? `options: ${options}` : "",
    ].filter(Boolean).join(" | ");
  }).join("\n");
}

function decodeCreateVotingSession(bytes: Uint8Array): DecodedCoordinatorActionPayload {
  const reader = new ProtoReader(bytes);
  let creator = "";
  let snapshotHeight = "0";
  let snapshotBlockhash = "";
  let proposalsHash = "";
  let voteEndTime = "0";
  let nullifierImtRoot = "";
  let ncRoot = "";
  const proposals: DecodedProposal[] = [];
  let description = "";
  let title = "";
  let discussionURL = "";
  let addressListRoot = "";
  let addressListSize = "0";
  while (!reader.eof()) {
    const field = reader.readField();
    if (!field) break;
    switch (field.number) {
      case 1:
        expectWire(field, 2, "creator");
        creator = reader.readString();
        break;
      case 2:
        expectWire(field, 0, "snapshot_height");
        snapshotHeight = reader.readUint64();
        break;
      case 3:
        expectWire(field, 2, "snapshot_blockhash");
        snapshotBlockhash = bytesToHex(reader.readBytes());
        break;
      case 4:
        expectWire(field, 2, "proposals_hash");
        proposalsHash = bytesToHex(reader.readBytes());
        break;
      case 5:
        expectWire(field, 0, "vote_end_time");
        voteEndTime = reader.readUint64();
        break;
      case 6:
        expectWire(field, 2, "nullifier_imt_root");
        nullifierImtRoot = bytesToHex(reader.readBytes());
        break;
      case 7:
        expectWire(field, 2, "nc_root");
        ncRoot = bytesToHex(reader.readBytes());
        break;
      case 8:
        expectWire(field, 2, "proposals");
        proposals.push(decodeProposal(reader.readBytes()));
        break;
      case 9:
        expectWire(field, 2, "description");
        description = reader.readString();
        break;
      case 10:
        expectWire(field, 2, "title");
        title = reader.readString();
        break;
      case 11:
        expectWire(field, 2, "discussion_url");
        discussionURL = reader.readString();
        break;
      case 12:
        expectWire(field, 2, "address_list_root");
        addressListRoot = bytesToHex(reader.readBytes());
        break;
      case 13:
        expectWire(field, 0, "address_list_size");
        addressListSize = reader.readUint64();
        break;
      default:
        reader.skip(field.wireType);
    }
  }
  return {
    rows: [
      detail("Creator", creator, true),
      detail("Title", title),
      detail("Description", description),
      detail("Discussion URL", discussionURL),
      detail("Snapshot height", snapshotHeight),
      detail("Vote end time", formatUnix(voteEndTime)),
      detail("Proposals", describeProposals(proposals)),
      detail("Proposals hash", proposalsHash, true),
      detail("Snapshot blockhash", snapshotBlockhash, true),
      detail("Nullifier IMT root", nullifierImtRoot, true),
      detail("NC root", ncRoot, true),
      ...(addressListRoot
        ? [
            detail("Bonsai address list root", addressListRoot, true),
            detail("Bonsai address list size", addressListSize),
          ]
        : []),
    ],
    value: {
      creator,
      title,
      description,
      discussion_url: discussionURL,
      snapshot_height: snapshotHeight,
      vote_end_time: voteEndTime,
      proposals: proposals.map((proposal) => ({
        id: proposal.id,
        title: proposal.title,
        description: proposal.description,
        options: proposal.options.map((option) => ({
          index: option.index,
          label: option.label,
          description: option.description,
        })),
        zip_number: proposal.zipNumber,
        forum_url: proposal.forumURL,
      })),
      proposals_hash: proposalsHash,
      snapshot_blockhash: snapshotBlockhash,
      nullifier_imt_root: nullifierImtRoot,
      nc_root: ncRoot,
      ...(addressListRoot
        ? { address_list_root: addressListRoot, address_list_size: addressListSize }
        : {}),
    },
  };
}

function decodedDescription(
  typeURL: string,
  payload: DecodedCoordinatorActionPayload,
): CoordinatorActionDescription {
  return {
    canApprove: true,
    rows: payload.rows,
    json: {
      type_url: typeURL,
      value: payload.value,
    },
    jsonDecoded: true,
  };
}

function rawPayloadJson(action: CoordinatorAction): CoordinatorActionDescription["json"] {
  return {
    type_url: action.payload?.type_url ?? "",
    value: action.payload?.value ?? "",
  };
}

export function describeCoordinatorActionPayload(action: CoordinatorAction): CoordinatorActionDescription {
  const typeURL = action.payload?.type_url ?? "";
  const value = action.payload?.value ?? "";
  if (!typeURL || !value) {
    return {
      canApprove: false,
      error: "Cannot approve: action payload is missing.",
      rows: [detail("Payload", "missing")],
      json: rawPayloadJson(action),
      jsonDecoded: false,
    };
  }

  try {
    const bytes = base64ToBytes(value);
    const typeName = payloadTypeName(typeURL);
    switch (typeName) {
      case "svote.v1.MsgCreateVotingSession":
        return decodedDescription(typeURL, decodeCreateVotingSession(bytes));
      case "svote.v1.MsgUpdateVoteManagers":
        return decodedDescription(typeURL, decodeUpdateVoteManagers(bytes));
      case "svote.v1.MsgScheduleUpgrade":
        return decodedDescription(typeURL, decodeScheduleUpgrade(bytes));
      case "svote.v1.MsgCancelUpgrade":
        return decodedDescription(typeURL, decodeCancelUpgrade(bytes));
      case "svote.v1.MsgSetEndorser":
        return decodedDescription(typeURL, decodeSetEndorser(bytes));
      case "svote.v1.MsgAuthorizedSend":
        return decodedDescription(typeURL, decodeAuthorizedSend(bytes));
      default:
        return {
          canApprove: false,
          error: `Cannot approve: unsupported action type ${typeURL}.`,
          rows: [detail("Payload type", typeURL, true)],
          json: rawPayloadJson(action),
          jsonDecoded: false,
        };
    }
  } catch (err) {
    return {
      canApprove: false,
      error: `Cannot approve: failed to decode payload (${err instanceof Error ? err.message : String(err)}).`,
      rows: [detail("Payload type", typeURL, true)],
      json: rawPayloadJson(action),
      jsonDecoded: false,
    };
  }
}
