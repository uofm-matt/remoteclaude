plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "com.matt.rclauncher"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.matt.rclauncher"
        minSdk = 29
        targetSdk = 34
        // CI stamps each build so two APKs can be told apart (the token dialog shows both):
        // the workflow run number, which only rises, and the commit it was built from.
        // versionName reads "<build>-<commit>", e.g. 35-0b0a070: the number says which of two
        // builds is newer, the commit says what is in it. It is in the settings panel of the
        // launcher page (via the user agent), on the "can't reach" screen, and in Android's
        // App info.
        val build = System.getenv("GITHUB_RUN_NUMBER")?.toIntOrNull() ?: 1
        versionCode = build
        versionName = System.getenv("GITHUB_SHA")?.let { "$build-${it.take(7)}" } ?: "local"
        // No token is ever baked into the APK: the repo is public and CI artifacts are
        // world-downloadable, so the app asks once and keeps it in prefs (stable signing
        // preserves that across updates). CI guards that no token can sneak back in.
        // Mac host:port — one source of truth for both activities. Override with RC_HOST;
        // include the scheme (e.g. http://host:8787) — it's used as a URL base verbatim.
        buildConfigField("String", "RC_HOST", "\"${System.getenv("RC_HOST") ?: "http://rc-launcher.local:8787"}\"")
    }

    // A stable signing key so CI builds share a signature: sideload can then update
    // in place (adb install -r) instead of uninstall+reinstall, which keeps the
    // home-screen icon and app data. Populated from the KEYSTORE_* Actions secrets;
    // empty for a local build (which just uses the default debug key).
    signingConfigs {
        create("stable") {
            System.getenv("KEYSTORE_FILE")?.let { ks ->
                storeFile = file(ks)
                storePassword = System.getenv("KEYSTORE_PASS")
                keyAlias = System.getenv("KEY_ALIAS")
                keyPassword = System.getenv("KEYSTORE_PASS")
            }
        }
    }

    buildTypes {
        debug {
            if (System.getenv("KEYSTORE_FILE") != null)
                signingConfig = signingConfigs.getByName("stable")
        }
        release {
            isMinifyEnabled = false
        }
    }

    buildFeatures {
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    testImplementation("junit:junit:4.13.2")  // JVM unit tests for the pure upload-resume logic
}
