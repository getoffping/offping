// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper

/**
 * The phone's small local database (app-private storage):
 *  - inbox: received texts until the server confirms it stored them (nothing is lost while it's away);
 *  - sent:  ids of replies already sent, so a reply the server offers again is never sent twice.
 * No message history is kept beyond that.
 */
class Store private constructor(context: Context) :
    SQLiteOpenHelper(context.applicationContext, "offping.db", null, 1) {

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL("CREATE TABLE inbox (id TEXT PRIMARY KEY, sender TEXT NOT NULL, body TEXT NOT NULL, " +
            "received_at TEXT NOT NULL, created INTEGER NOT NULL)")
        db.execSQL("CREATE TABLE sent (id TEXT PRIMARY KEY, at INTEGER NOT NULL)")
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {}

    @Synchronized
    fun add(sms: Sms) {
        val row = ContentValues().apply {
            put("id", sms.id); put("sender", sms.sender); put("body", sms.body)
            put("received_at", sms.receivedAt); put("created", System.currentTimeMillis())
        }
        writableDatabase.insertWithOnConflict("inbox", null, row, SQLiteDatabase.CONFLICT_IGNORE)
    }

    @Synchronized
    fun pending(limit: Int): List<Sms> =
        readableDatabase.rawQuery("SELECT id, sender, body, received_at FROM inbox ORDER BY created LIMIT $limit", null)
            .use { c -> buildList { while (c.moveToNext()) add(Sms(c.getString(0), c.getString(1), c.getString(2), c.getString(3))) } }

    @Synchronized
    fun remove(ids: List<String>) {
        val db = writableDatabase
        for (id in ids) db.delete("inbox", "id = ?", arrayOf(id))
    }

    @Synchronized
    fun queued(): Int = readableDatabase.rawQuery("SELECT COUNT(*) FROM inbox", null).use { c -> if (c.moveToFirst()) c.getInt(0) else 0 }

    @Synchronized
    fun wasSent(id: String): Boolean =
        readableDatabase.rawQuery("SELECT 1 FROM sent WHERE id = ?", arrayOf(id)).use { it.moveToFirst() }

    @Synchronized
    fun markSent(id: String) {
        val row = ContentValues().apply { put("id", id); put("at", System.currentTimeMillis()) }
        writableDatabase.insertWithOnConflict("sent", null, row, SQLiteDatabase.CONFLICT_REPLACE)
    }

    /** Sent ids are only needed while the server might offer a reply again (minutes); keep two days. */
    @Synchronized
    fun prune() {
        writableDatabase.delete("sent", "at < ?", arrayOf((System.currentTimeMillis() - 2 * 86_400_000L).toString()))
    }

    companion object {
        @Volatile private var instance: Store? = null
        fun get(context: Context): Store = instance ?: synchronized(this) { instance ?: Store(context).also { instance = it } }
    }
}
