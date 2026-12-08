// SPDX-License-Identifier: MPL-2.0

// CI only (ci.yml): Maven Central limits GitHub's shared machines (HTTP 403 or
// 429), and Gradle then fails to resolve even the Kotlin plugin. Google's copy
// of Maven Central is read first; the project's own repositories, Maven
// Central among them, still follow it for anything the copy lacks. Android's
// own artifacts are only on Google's Maven: they skip the copy.
val mirror = "https://maven-central.storage-download.googleapis.com/maven2/"
val androidOnly = "(com\\.android|androidx|com\\.google\\.android)(\\..*)?"

beforeSettings {
    pluginManagement.repositories.maven {
        name = "MavenCentralMirror"
        url = uri(mirror)
        content { excludeGroupByRegex(androidOnly) }
    }
    dependencyResolutionManagement.repositories.maven {
        name = "MavenCentralMirror"
        url = uri(mirror)
        content { excludeGroupByRegex(androidOnly) }
    }
}
