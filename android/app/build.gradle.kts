// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.
import java.util.Properties

plugins {
    id("com.android.application")
}

// The release key lives outside the repo (never commit it): OFFPING_KEYSTORE names a properties file with
// storeFile, storePassword, keyAlias and keyPassword; default ~/.config/offping-android/keystore.properties.
// Without it, release builds are unsigned and debug builds use Android's debug key.
val keystoreFile = file(System.getenv("OFFPING_KEYSTORE")
    ?: "${System.getProperty("user.home")}/.config/offping-android/keystore.properties")
val keystore = Properties().apply { if (keystoreFile.isFile) keystoreFile.inputStream().use { load(it) } }

android {
    namespace = "io.github.getoffping.gateway"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.getoffping.gateway"
        minSdk = 29 // Android 10
        targetSdk = 35
        versionCode = 4
        versionName = "0.2.1"
    }

    signingConfigs {
        if (keystore.isNotEmpty()) {
            create("release") {
                storeFile = file(keystore.getProperty("storeFile"))
                storePassword = keystore.getProperty("storePassword")
                keyAlias = keystore.getProperty("keyAlias")
                keyPassword = keystore.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            if (keystore.isNotEmpty()) signingConfig = signingConfigs.getByName("release")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}

dependencies {
    // No runtime libraries: the app uses only Android's own APIs (and the Kotlin standard library).
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20260814") // Android's org.json, for tests on the computer
}
