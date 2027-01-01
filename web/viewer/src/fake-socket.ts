/** A WebSocket for tests that plays the server's side. */
import { decodeInputPayload, type InputEnvelope, PACKET_TYPE_ACK, PACKET_TYPE_CONTROL, PACKET_TYPE_INPUT, PROTOCOL_HEADER_SIZE } from "./protocol";

export const text = (value: string): number[] => [...new TextEncoder().encode(value)];

export class FakeSocket {
  static readonly OPEN = 1;
  static all: FakeSocket[] = [];
  readyState = 1;
  onopen?: () => void;
  onclose?: () => void;
  onmessage?: (event: { data: ArrayBuffer }) => void;
  constructor() { FakeSocket.all.push(this); }
  inputs: InputEnvelope[] = [];
  controls: unknown[] = [];
  send(buffer: ArrayBuffer): void {
    if (new DataView(buffer).getUint8(1) === PACKET_TYPE_INPUT) {
      this.inputs.push(decodeInputPayload(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE)));
    }
    if (new DataView(buffer).getUint8(1) === PACKET_TYPE_CONTROL) {
      this.controls.push(JSON.parse(new TextDecoder().decode(new Uint8Array(buffer, PROTOCOL_HEADER_SIZE))));
    }
  }
  close(): void {
    if (this.readyState === 1) {
      this.readyState = 3;
      this.onclose?.();
    }
  }
  receive(type: number, payload: number[] = []): void {
    const buffer = new ArrayBuffer(PROTOCOL_HEADER_SIZE + payload.length);
    const view = new DataView(buffer);
    view.setUint8(0, 1);
    view.setUint8(1, type);
    view.setUint32(16, payload.length);
    new Uint8Array(buffer).set(payload, PROTOCOL_HEADER_SIZE);
    this.onmessage?.({ data: buffer });
  }
  start(canControl = false): void {
    this.onopen?.();
    this.receive(PACKET_TYPE_ACK, [1]);
    this.receive(PACKET_TYPE_ACK, [1, canControl ? 1 : 0, ...text("viewer-7")]);
  }
}
