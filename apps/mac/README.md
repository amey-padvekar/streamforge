# StreamForge for Mac

The app for the person who shares. It opens from the share page, asks before it shares anything, and stops sharing when you stop it, quit it, or it crashes. The Rust agent inside does the work.

Needs macOS 14 or later. Build it with Xcode and Rust installed:

```bash
apps/mac/build.sh
open apps/mac/build/StreamForge.app
```

Move the app to Applications and open it once, so that macOS knows its links. Then create a link on the share page and choose **Open StreamForge**. The first time, macOS asks for Screen Recording, and for Accessibility if you allow control.

A build without a signing identity works on your own Mac only. macOS blocks it on others, and asks for the permissions again after every build. To give it to other people, set `SIGN_IDENTITY` and `NOTARY_PROFILE` as `build.sh` explains. That needs a paid Apple Developer account. The app is built for the processor of the Mac that builds it.

## Open it from your own product

```
streamforge://share?server=https%3A%2F%2Fstream.example.com&session=<sessionId>&token=<agentToken>
```

Add `&control=true` to allow control, and `&key=<key>` for a private session. Any website can open such a link, so the app always shows the server's name and asks first.

Tests: `swift test --package-path apps/mac`
