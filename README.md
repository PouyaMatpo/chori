# chori

chori is a VPN and proxy client for Windows, Linux and Android. It is built on [Xray-core](https://github.com/XTLS/Xray-core), with a Flutter interface.

You need an access code to use it.

## What it does

- Tests connection routes and picks a fast one that works.
- Connects in one of three modes: a local proxy, the system proxy, or a VPN for the whole device.
- Lets you choose which sites and apps go through the connection and which go direct.
- Downloads new versions in the background and installs them when you press Update.

## Download

Get the latest version from the [releases page](https://github.com/shayandrg/chori/releases/latest).

| System | File |
| --- | --- |
| Windows 10 and 11 | `chori-windows.exe` |
| Linux (x86_64) | `chori-linux.AppImage` |
| Android 7 and later | `chori-android.apk` |

On Windows, VPN mode also needs the [Windows Packet Filter](https://github.com/wiresock/ndisapi/releases) driver. The other modes work without it.

## Changes to your system

- System proxy mode changes the proxy setting of your computer. chori restores it when you disconnect or quit.
- VPN mode sends the traffic of the whole device through chori while it is connected.
- "Allow LAN devices" is on by default, so other devices on your network can use the proxy. You can turn it off in Settings.
- "Run at startup" is off until you turn it on.

To remove chori on Windows, open Settings > Apps and uninstall it. On Android, uninstall it like any other app. On Linux, turn off "Run at startup" and delete the AppImage file.

## Check a download

GitHub Actions builds every release from the code in this repository. To confirm that a file came from here, run:

```
gh attestation verify chori-windows.exe -R shayandrg/chori
```

## Code signing policy

Windows signing is being set up. Releases are not signed for Windows yet.

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

- Committers and reviewers: [shayandrg](https://github.com/shayandrg)
- Approvers: [shayandrg](https://github.com/shayandrg)

See the [privacy policy](PRIVACY.md).

## License

[GPL-3.0](LICENSE). Routing data comes from [Iran-v2ray-rules](https://github.com/Chocolate4U/Iran-v2ray-rules), also GPL-3.0.
