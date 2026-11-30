#!/usr/bin/env bash
# usage: sampler.sh <container> <db> <outfile> [interval=1]  -- runs until killed. CSV: epoch,cpu%,mem,blockio,conns,active,idle_in_tx,blks_read,blks_hit,tup_ret,tup_fetch,commits
C=$1; DB=$2; OUT=$3; IV=${4:-1}
echo "epoch,cpu_pct,mem,blockio,conns,active,idle_in_tx,blks_read,blks_hit,tup_returned,tup_fetched,xact_commit" > $OUT
while true; do
  st=$(docker stats --no-stream --format '{{.CPUPerc}};{{.MemUsage}};{{.BlockIO}}' $C | tr -d ' ' | tr ';' ',' | sed 's/%//')
  q=$(docker exec $C psql -U vsf -d $DB -tA -F, -c "select (select count(*) from pg_stat_activity where datname='$DB'), (select count(*) from pg_stat_activity where datname='$DB' and state='active' and pid<>pg_backend_pid()), (select count(*) from pg_stat_activity where datname='$DB' and state like 'idle in%'), blks_read, blks_hit, tup_returned, tup_fetched, xact_commit from pg_stat_database where datname='$DB'")
  echo "$(date +%s.%N | cut -c1-14),$st,$q" >> $OUT
  sleep $IV
done
