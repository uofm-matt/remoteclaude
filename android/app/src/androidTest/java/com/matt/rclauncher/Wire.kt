package com.matt.rclauncher

import java.io.Closeable
import java.io.IOException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.ConcurrentLinkedQueue
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicLong
import kotlin.concurrent.thread
import okhttp3.HttpUrl

/** A wire to [server] that breaks. The next connections each carry as many bytes as [breaksAfter]
 *  says, both ways together, and are then cut. The ones after those hold. */
internal class Wire(private val server: HttpUrl) : Closeable {
    private val door = ServerSocket(0, 50, InetAddress.getByName(server.host))
    private val limits = ConcurrentLinkedQueue<Long>()
    val address: HttpUrl = server.newBuilder().port(door.localPort).build()

    /** The connections stop for a while after this many bytes: [held] opens then, and [goOn] ends it. */
    @Volatile var holdsAfter = Long.MAX_VALUE
    val held = CountDownLatch(1)
    val goOn = CountDownLatch(1)

    fun breaksAfter(vararg bytes: Long) = limits.addAll(bytes.toList())

    init {
        thread(isDaemon = true) {
            while (true) {
                val phone = try { door.accept() } catch (e: IOException) { return@thread }
                val box = Socket(server.host, server.port)
                val left = AtomicLong(limits.poll() ?: Long.MAX_VALUE)
                carry(phone, box, left)
                carry(box, phone, left)
            }
        }
    }

    private fun carry(from: Socket, to: Socket, left: AtomicLong) = thread(isDaemon = true) {
        try {
            val buffer = ByteArray(16_384)
            var carried = 0L
            while (true) {
                val n = from.getInputStream().read(buffer)
                carried += n
                if (carried > holdsAfter) {
                    held.countDown()
                    goOn.await()
                }
                if (n < 0 || left.addAndGet(-n.toLong()) < 0) break
                to.getOutputStream().write(buffer, 0, n)
            }
        } catch (e: IOException) {
            // the other direction was cut
        }
        from.close()
        to.close()
    }

    override fun close() = door.close()
}
