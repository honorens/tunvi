package app.tunvi;

import static org.junit.Assert.*;

import java.io.ByteArrayInputStream;
import java.io.IOException;

import org.junit.Test;

public class ProfileStoreTest {
    @Test public void documentReaderAcceptsExactLimit() throws IOException {
        byte[] input = new byte[ProfileStore.LINK_LIMIT];
        input[input.length - 1] = 42;
        assertArrayEquals(input, ProfileStore.readLimited(new ByteArrayInputStream(input), input.length));
    }

    @Test(expected = IOException.class)
    public void documentReaderRejectsOneBytePastLimit() throws IOException {
        byte[] input = new byte[ProfileStore.LINK_LIMIT + 1];
        ProfileStore.readLimited(new ByteArrayInputStream(input), ProfileStore.LINK_LIMIT);
    }
}
