import type { Renderer } from "./renderer";

const GATHER_TIMEOUT_MS = 2000;

/** Receives the session's WebRTC video and draws it. */
export class VideoReceiver {
  private readonly peer = new RTCPeerConnection();
  private closed = false;

  constructor(renderer: Renderer, onPicture: () => void) {
    this.peer.ontrack = ({ track, receiver }) => {
      receiver.jitterBufferTarget = 0; // Show pictures at once: a remote desktop needs speed more than smoothness.
      const video = document.createElement("video");
      video.muted = true; // Browsers only start muted video by themselves.
      video.srcObject = new MediaStream([track]);
      const draw = (): void => {
        if (this.closed) {
          return;
        }
        renderer.drawVideo(video);
        onPicture();
        video.requestVideoFrameCallback(draw);
      };
      video.requestVideoFrameCallback(draw);
      video.play().catch((error: unknown) => console.warn("video did not start", { role: "viewer", errorCategory: "internal", error }));
    };
  }

  /** Returns the answer to the server's offer, with this browser's addresses in it. */
  async answer(offer: string): Promise<string> {
    await this.peer.setRemoteDescription({ type: "offer", sdp: offer });
    await this.peer.setLocalDescription(await this.peer.createAnswer());
    if (this.peer.iceGatheringState !== "complete") {
      await new Promise<void>((resolve) => {
        window.setTimeout(resolve, GATHER_TIMEOUT_MS); // The addresses found by then are usually enough.
        this.peer.onicegatheringstatechange = () => {
          if (this.peer.iceGatheringState === "complete") {
            resolve();
          }
        };
      });
    }
    return this.peer.localDescription?.sdp ?? "";
  }

  close(): void {
    this.closed = true;
    this.peer.close();
  }
}
