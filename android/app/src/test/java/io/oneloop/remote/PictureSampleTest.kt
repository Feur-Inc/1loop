// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class PictureSampleTest {
    // A 4000×3000 photo for a tile of about 240 pixels is read at 1/8 (500×375), not whole.
    @Test
    fun aPhotoIsReadSmall() {
        assertEquals(8, pictureSample(4000, 3000, 240))
        assertEquals(1, pictureSample(300, 200, 240))
        assertEquals(32, pictureSample(8000, 8000, 240))
    }
}
