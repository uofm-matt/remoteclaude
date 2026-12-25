package com.matt.rclauncher;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.res.AssetFileDescriptor;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.provider.OpenableColumns;
import java.io.File;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * Another app that shares files, and not always well. The first part of the path says how:
 * lies has a size that is too small, fresh makes its file anew each time, range is a part of a
 * bigger file, stream has no size, sized is a stream with one, late a sized one that starts
 * further in, short ends before its size, long goes on after it, breaks fails halfway, hangs
 * never sends, silent does not say its name.
 * It runs in a process of its own, where the app's Kotlin library is not, so it is Java.
 */
public class OtherApp extends ContentProvider {
    static final int SIZE = 100_000;
    private static final int BEFORE = 5_000;
    private static final List<ParcelFileDescriptor> kept = new ArrayList<>();

    static byte[] content() {
        byte[] bytes = new byte[SIZE];
        for (int i = 0; i < SIZE; i++) bytes[i] = (byte) (i * 31);
        return bytes;
    }

    @Override public boolean onCreate() {
        return true;
    }

    @Override public Cursor query(Uri uri, String[] columns, String where, String[] with, String order) {
        if (how(uri).equals("silent")) SystemClock.sleep(120_000);
        MatrixCursor table = new MatrixCursor(columns);
        MatrixCursor.RowBuilder row = table.newRow();
        for (String column : columns) {
            if (column.equals(OpenableColumns.DISPLAY_NAME)) row.add(uri.getLastPathSegment());
            else if (column.equals(OpenableColumns.SIZE) && how(uri).equals("lies")) row.add(400);
            else row.add(null);
        }
        return table;
    }

    @Override public AssetFileDescriptor openAssetFile(Uri uri, String mode) throws FileNotFoundException {
        long size = switch (how(uri)) {
            case "sized", "late", "short", "range" -> SIZE;
            case "long" -> SIZE / 2;
            default -> AssetFileDescriptor.UNKNOWN_LENGTH;
        };
        boolean later = how(uri).equals("range") || how(uri).equals("late");
        return new AssetFileDescriptor(openFile(uri, mode), later ? BEFORE : 0, size);
    }

    @Override public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        try {
            if (Arrays.asList("lies", "fresh", "range").contains(how(uri))) {
                File file = File.createTempFile("shared", null, getContext().getCacheDir());
                try (OutputStream out = new FileOutputStream(file)) {
                    if (how(uri).equals("range")) out.write(new byte[BEFORE]);
                    out.write(content());
                    if (how(uri).equals("range")) out.write(new byte[BEFORE]);
                }
                return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY);
            }
            ParcelFileDescriptor[] pipe = ParcelFileDescriptor.createReliablePipe();
            if (how(uri).equals("hangs")) kept.add(pipe[1]);
            else new Thread(() -> send(pipe[1], how(uri))).start();
            return pipe[0];
        } catch (IOException e) {
            throw new FileNotFoundException(e.toString());
        }
    }

    private static void send(ParcelFileDescriptor to, String how) {
        boolean breaks = how.equals("breaks");
        try (OutputStream out = new ParcelFileDescriptor.AutoCloseOutputStream(to)) {
            if (how.equals("late")) out.write(new byte[BEFORE]);
            out.write(content(), 0, breaks || how.equals("short") ? SIZE / 2 : SIZE);
            if (breaks) to.closeWithError("the other app gave up");
        } catch (IOException e) {
            // the reader left
        }
    }

    private static String how(Uri uri) {
        return uri.getPathSegments().get(0);
    }

    @Override public String getType(Uri uri) {
        return "application/octet-stream";
    }

    @Override public Uri insert(Uri uri, ContentValues values) {
        return null;
    }

    @Override public int delete(Uri uri, String where, String[] with) {
        return 0;
    }

    @Override public int update(Uri uri, ContentValues values, String where, String[] with) {
        return 0;
    }
}
