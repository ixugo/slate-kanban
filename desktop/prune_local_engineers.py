#!/usr/bin/env python3
"""一次性清理 SLATE-167 本机名册。退出 Slate 后传入明确的配置目录。"""

import argparse
from contextlib import closing
import fcntl
import json
import os
from pathlib import Path
import sqlite3
from tempfile import NamedTemporaryFile

TEMPLATE_ENGINEERS = (("Atlas", "dev"), ("Orion", "dev"), ("Sentinel", "review"))


def prune(db):
    retained = {}
    for name, kind in TEMPLATE_ENGINEERS:
        row = db.execute(
            """SELECT id FROM engineers WHERE lower(name) = lower(?) AND kind = ?
               ORDER BY (name = ?) DESC, id LIMIT 1""",
            (name, kind, name),
        ).fetchone()
        if row is None:
            raise ValueError(f"缺少研发模板工程师 {name}，清理已取消")
        retained[name, kind] = row[0]

    # 同名且同角色的旧副本共用模板身份。保留项目的团队名额和既有成员排序。
    for (name, kind), engineer_id in retained.items():
        db.execute(
            """INSERT OR IGNORE INTO board_team (board_id, engineer_id, sort, created_at)
               SELECT t.board_id, ?, t.sort, t.created_at
               FROM board_team t JOIN engineers e ON e.id = t.engineer_id
               WHERE lower(e.name) = lower(?) AND e.kind = ? AND e.id <> ?
               ORDER BY t.sort, t.id""",
            (engineer_id, name, kind, engineer_id),
        )

    keep = tuple(retained.values())
    cards = db.execute(
        """UPDATE cards
           SET engineer_id = CASE WHEN engineer_id NOT IN (?, ?, ?) THEN 0 ELSE engineer_id END,
               claimed_by = CASE WHEN claim_engineer_id NOT IN (0, ?, ?, ?) THEN '' ELSE claimed_by END,
               claim_expires_at = CASE WHEN claim_engineer_id NOT IN (0, ?, ?, ?) THEN NULL ELSE claim_expires_at END,
               claim_engineer_id = CASE WHEN claim_engineer_id NOT IN (?, ?, ?) THEN 0 ELSE claim_engineer_id END,
               updated_at = CURRENT_TIMESTAMP, version = version + 1
           WHERE archived_at IS NULL
             AND (engineer_id NOT IN (0, ?, ?, ?) OR claim_engineer_id NOT IN (0, ?, ?, ?))""",
        keep * 6,
    ).rowcount
    db.execute("DELETE FROM board_team WHERE engineer_id NOT IN (?, ?, ?)", keep)
    removed = db.execute("DELETE FROM engineers WHERE id NOT IN (?, ?, ?)", keep).rowcount
    return retained, removed, cards


def stage_settings(db, settings):
    """清理已删除工程师的本机执行配置，同时兼容旧的看板宿主绑定。"""
    if not settings.exists():
        return None
    config = json.loads(settings.read_text(encoding="utf-8"))
    if not isinstance(config, dict):
        raise ValueError("桌面调度的宿主配置格式无效")
    key = "profiles" if "profiles" in config else "hosts"
    bindings = config.get(key)
    if bindings is None:
        return None
    if not isinstance(bindings, dict):
        raise ValueError("桌面调度的宿主配置格式无效")
    if key == "profiles":
        member_ids = {str(row[0]) for row in db.execute("SELECT id FROM engineers")}
    else:
        member_ids = {str(row[0]) for row in db.execute(
            "SELECT engineer_id FROM board_team WHERE board_id = ?", (config.get("board_id", 0),),
        )}
    valid = {engineer_id: profile for engineer_id, profile in bindings.items() if engineer_id in member_ids}
    if valid == bindings:
        return None
    config[key] = valid
    if not valid:
        config["enabled"] = False
    temp = None
    try:
        with NamedTemporaryFile(mode="w", encoding="utf-8", prefix=".prune-engineers-", dir=settings.parent, delete=False) as file:
            temp = Path(file.name)
            json.dump(config, file, ensure_ascii=False)
            file.flush()
            os.fsync(file.fileno())
        return temp
    except BaseException:
        if temp is not None:
            temp.unlink(missing_ok=True)
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("config_dir", type=Path)
    args = parser.parse_args()
    directory = args.config_dir.resolve(strict=True)
    database = directory / "data.db"
    settings = directory / "desktop-dispatch.json"
    staged = None
    try:
        with (directory / "slate.lock").open("a+b") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError as err:
                raise ValueError("Slate 还在使用这个目录，退出程序后再运行") from err
            with closing(sqlite3.connect(f"{database.as_uri()}?mode=rw", uri=True)) as db:
                with db:
                    db.execute("BEGIN IMMEDIATE")
                    retained, removed, cards = prune(db)
                    staged = stage_settings(db, settings)
                if staged is not None:
                    os.replace(staged, settings)
    except (OSError, ValueError, KeyError, sqlite3.Error) as err:
        parser.exit(1, f"清理未完成：{err}\n")
    finally:
        if staged is not None:
            staged.unlink(missing_ok=True)
    names = "、".join(f"{name}（ID {engineer_id}）" for (name, _), engineer_id in retained.items())
    print(f"保留 {names}。移除 {removed} 位工程师，更新 {cards} 张任务卡。")


if __name__ == "__main__":
    main()
