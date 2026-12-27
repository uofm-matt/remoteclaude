import java.security.cert.CertificateFactory
import javax.inject.Inject

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.kotlin.plugin.serialization")
}

android {
    namespace = "com.matt.rclauncher"
    compileSdk { version = release(37) { minorApiLevel = 1 } }

    defaultConfig {
        applicationId = "com.matt.rclauncher"
        minSdk = 29
        // shortcut: 34, because 35 limits a data-sync service to 6 hours a day and 37 asks the
        // user before the app may reach the local network; raise it when a phone refuses 34
        targetSdk = 34
        // CI stamps each build so two APKs can be told apart (the pairing screen and the settings show both):
        // the workflow run number, which only rises, and the commit it was built from.
        // versionName reads "<build>-<commit>", e.g. 35-0b0a070: the number says which of two
        // builds is newer, the commit says what is in it.
        val build = System.getenv("GITHUB_RUN_NUMBER")?.toIntOrNull() ?: 1
        versionCode = build
        versionName = System.getenv("GITHUB_SHA")?.let { "$build-${it.take(7)}" } ?: "local"
        // No token is ever baked into the APK: the repo is public and CI artifacts are
        // world-downloadable, so the app asks once and keeps it, encrypted by the phone's Keystore
        // (stable signing preserves that across updates). CI guards that no token can sneak back in.
        // What the pairing screen offers as the server's address, e.g. https://host:8788.
        buildConfigField("String", "RC_HOST", "\"${System.getenv("RC_HOST").orEmpty()}\"")
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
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
        // What goes on the phone. Nobody with a cable can read the app's data out of it, as they
        // can with a debug build.
        release {
            isMinifyEnabled = false
            if (System.getenv("KEYSTORE_FILE") != null)
                signingConfig = signingConfigs.getByName("stable")
        }
    }

    // RC_CA_PEM is the public certificate of the private CA that signed the Mac's HTTPS
    // certificate (`rcgo cert`). With it, every build trusts that CA and nothing else for
    // HTTPS; without it, the phone's own list. A build type's folder overrides the file in
    // main. Only the one parsed certificate is written, so nothing else in the variable, such
    // as a second CA or a key, can reach the APK. The folder is not under build/, which a
    // `clean` in the same run would empty after this has run.
    System.getenv("RC_CA_PEM")?.takeIf { it.isNotBlank() }?.let { pem ->
        val ca = CertificateFactory.getInstance("X.509").generateCertificates(pem.byteInputStream()).single()
        val res = rootDir.resolve(".gradle/rc-ca/res")
        res.resolve("raw").mkdirs()
        res.resolve("raw/rc_ca.der").writeBytes(ca.encoded)
        res.resolve("xml").mkdirs()
        res.resolve("xml/network_security_config.xml").writeText(
            """<?xml version="1.0" encoding="utf-8"?>
<network-security-config>
    <base-config cleartextTrafficPermitted="false">
        <trust-anchors>
            <certificates src="@raw/rc_ca" />
        </trust-anchors>
    </base-config>
</network-security-config>
"""
        )
        for (type in listOf("debug", "release")) sourceSets.getByName(type).res.directories += res.path
    }

    buildFeatures {
        buildConfig = true
        compose = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

/** Writes the Kotlin types of api/v1.yaml, so the app cannot disagree with the document. */
abstract class GenerateTypes @Inject constructor(private val exec: ExecOperations) : DefaultTask() {
    @get:InputFile @get:PathSensitive(PathSensitivity.NONE) abstract val spec: RegularFileProperty
    @get:Classpath abstract val generator: ConfigurableFileCollection
    @get:OutputDirectory abstract val out: DirectoryProperty

    @TaskAction
    fun run() {
        out.get().asFile.deleteRecursively()
        exec.javaexec {
            classpath = generator
            mainClass.set("org.openapitools.codegen.OpenAPIGenerator")
            args(
                "generate", "-g", "kotlin", "-i", spec.get().asFile, "-o", out.get().asFile,
                "--global-property", "models,supportingFiles=OffsetDateTimeAdapter.kt,modelDocs=false,modelTests=false",
                "--additional-properties",
                listOf(
                    "packageName=com.matt.rclauncher.api", "sourceFolder=kotlin",
                    "library=jvm-okhttp4", "serializationLibrary=kotlinx_serialization",
                    "enumUnknownDefaultCase=true",
                ).joinToString(","),
            )
        }
    }
}

val openapiGenerator = configurations.create("openapiGenerator")

val generateTypes = tasks.register<GenerateTypes>("generateTypes") {
    spec = rootDir.resolve("../api/v1.yaml")
    generator.from(openapiGenerator)
}

androidComponents {
    onVariants { it.sources.kotlin!!.addGeneratedSourceDirectory(generateTypes, GenerateTypes::out) }
}

// a contract test's server is new each time, so an earlier result says nothing about it
tasks.withType<Test>().configureEach { outputs.upToDateWhen { System.getenv("RC_TLS_BASE") == null } }

dependencies {
    openapiGenerator("org.openapitools:openapi-generator-cli:7.28.0")

    implementation(platform("androidx.compose:compose-bom:2026.11.01"))
    implementation("androidx.compose.material3:material3")
    implementation("androidx.activity:activity-compose:1.13.1")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.11.1")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:2.11.1")
    implementation("com.squareup.okhttp3:okhttp:5.5.1")
    implementation("org.conscrypt:conscrypt-android:2.10.0")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.12.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.11.0")
    // signing in with Google: Android's own sheet, the part of it that asks Play services, and
    // the types of what comes back
    implementation("androidx.credentials:credentials:1.6.0")
    implementation("androidx.credentials:credentials-play-services-auth:1.6.0")
    implementation("com.google.android.libraries.identity.googleid:googleid:1.2.1")
    constraints {
        // Play services asks for one that is too old for asking permissions, which lint refuses
        implementation("androidx.fragment:fragment:1.8.9")
    }

    androidTestImplementation(platform("androidx.compose:compose-bom:2026.11.01"))
    androidTestImplementation("androidx.compose.ui:ui-test-junit4")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
    androidTestImplementation("androidx.test:rules:1.7.0")

    testImplementation("junit:junit:4.13.2")
    testImplementation("com.squareup.okhttp3:mockwebserver3:5.5.1")
    testImplementation("com.squareup.okhttp3:okhttp-tls:5.5.1")
}
