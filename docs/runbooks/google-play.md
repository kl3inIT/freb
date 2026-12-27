# Releasing the Android app on Google Play

FREB's Android app, `tech.freb.app`, reaches testers through Google Play's internal testing track. A person starts the [Google Play](../../.github/workflows/google-play.yml) workflow, and the reviewer of the GitHub environment `google-play` approves it. The workflow builds the App Bundle from `main` and signs it with the team's upload key. It checks the bundle, then uploads it to the track. The App Store is handled separately, in SEC-14.

## What checks a bundle

[Mobile](../../.github/workflows/mobile.yml)'s Google Play bundle job builds the same release bundle on every pull request, signed with a key made for that run only, and runs the same checks:

- **Signed with an upload key.** `keytool -printcert` must find a signer that is not Android's debug key. Without `android/key.properties`, a release build falls back to the debug key, which Google Play refuses.
- **`gplay preflight`** ([tamtom/play-console-cli](https://github.com/tamtom/play-console-cli)) reads the bundle offline. It checks the manifest flags, restricted permissions, 64-bit and 16 KB page alignment, secrets left in the bundle, billing, privacy SDKs, the target API floor and the size. It fails on an error. Its warning about `BUNDLE-METADATA/com.android.tools.build.gradle/app-metadata.properties` is expected: the Android Gradle plugin writes that file into every bundle, and it never reaches a phone.
- **`greenlight playscan`** ([RevylAI/greenlight](https://github.com/RevylAI/greenlight)) checks the app against Google Play's policies and deadlines twice. With `--aab` it reads the merged manifest and the native code; on the source it reads the dependencies, which a built bundle no longer names. It fails on a critical or high finding. It warns that `libapp.so`, the app's Dart code compiled by Flutter rather than by the NDK, has no `GNU_RELRO` segment, which matters on phones with 16 KB memory pages. The app has not yet been tried on such a phone or emulator.

[`mobile/android/play-tools.sh`](../../mobile/android/play-tools.sh) installs both tools, pinned by the SHA-256 each release publishes. To update one, change its version and checksum there.

Flutter sets the target SDK (36 with Flutter 3.47.7, as Google Play has required since 31 August 2026). It also turns on R8 shrinking for release builds. The app's Gradle file sets neither.

## Set up once

1. **The Play Console app.** In the organization's Google Play Console, create the app FREB: default language Vietnamese, an app, free. Keep Play App Signing on, so Google holds the key that signs what users install and the team holds only the upload key.
2. **The upload key.** Make it on a trusted computer with `keytool`, typing the passwords at its prompts so they stay out of the shell's history. Use letters and digits only, since `key.properties` does not escape them.

   ```sh
   keytool -genkeypair -keystore freb-upload.jks -alias upload -keyalg RSA -keysize 4096 -validity 10000
   ```

   Keep the file and both passwords in the team's password manager. Never put them in Git: `mobile/android/.gitignore` ignores `key.properties`, `*.jks` and `*.keystore`.
3. **The service account.** In a Google Cloud project, turn on the Google Play Android Developer API and create a service account with a JSON key. In the Play Console's Users and permissions, invite its email and give it release rights to testing tracks for FREB only.
4. **The GitHub environment `google-play`.** Limit its deployment branches to `main` and give it a required reviewer:

   | Kind | Name | Value |
   | --- | --- | --- |
   | secret | `ANDROID_UPLOAD_KEYSTORE_BASE64` | The upload key file, base64 on one line (`base64 -w0 freb-upload.jks`) |
   | secret | `ANDROID_UPLOAD_STORE_PASSWORD` | The keystore's password |
   | secret | `ANDROID_UPLOAD_KEY_PASSWORD` | The key's password |
   | variable | `ANDROID_UPLOAD_KEY_ALIAS` | `upload` |
   | secret | `GOOGLE_PLAY_SERVICE_ACCOUNT_JSON` | The service account's JSON key |

5. **The first bundle, by hand.** Google's API cannot release a new app that has no release yet. Run Google Play with `upload` off, download the signed bundle from the run's summary, and upload it in the Play Console as an internal testing release. Then add the testers' email list and roll the release out.
6. **Google sign-in on builds from Google Play.** A build installed from Google Play is signed with Google's app signing key, not the upload key. Copy that key's SHA-1 from the Play Console (Test and release › App integrity) into an Android OAuth client for `tech.freb.app`, and add the client ID to `SECONDBITE_GOOGLE_CLIENT_IDS` after the web's ([mobile README](../../mobile/README.md#signing-in-with-google)).

## Release to internal testing

Run Google Play from `main` with the track `internal`, and approve the run. The run number becomes the version code, so each run's build is newer than the last. A run that is cancelled or fails before the upload uses up its number. The signed bundle stays on the run for 14 days, and anyone signed in to GitHub can download it, as with every artifact of this public repository.

Testers install the app from the opt-in link of the internal testing track. A release on that track needs no review by Google.

## When it fails

- **The version code is already used.** A re-run of the same run builds the same code. Start a new run instead.
- **"Only releases with status draft may be created on draft app".** The app has never had a release rolled out. Do step 5 of the setup.
- **A check fails.** The run stops before the upload, and its log names the finding and how to fix it. Fix it through a pull request, whose Google Play bundle job runs the same check.
- **The upload key is lost or leaked.** Ask for an upload key reset in the Play Console (Test and release › App integrity). Make a new key, then replace the three upload key secrets. Users keep their installed app, since Google's app signing key does not change.
