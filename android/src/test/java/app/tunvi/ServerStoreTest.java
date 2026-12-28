package app.tunvi;

import static org.junit.Assert.*;

import java.io.ByteArrayInputStream;
import java.io.IOException;

import org.junit.Test;

public class ServerStoreTest {
    @Test public void documentReaderAcceptsExactLimit() throws IOException {
        byte[] input = new byte[ServerStore.LIMIT];
        input[input.length - 1] = 42;
        assertArrayEquals(input, ServerStore.readLimited(new ByteArrayInputStream(input), input.length));
    }

    @Test(expected = IOException.class)
    public void documentReaderRejectsOneBytePastLimit() throws IOException {
        byte[] input = new byte[ServerStore.LIMIT + 1];
        ServerStore.readLimited(new ByteArrayInputStream(input), ServerStore.LIMIT);
    }
}
