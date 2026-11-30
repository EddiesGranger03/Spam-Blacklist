#!/usr/bin/env bash
# an.sh <sampler.csv> <start> <end> : averages over [start,end]
awk -F, -v s=$2 -v e=$3 'NR>1 && $1>=s && $1<=e { n++; cpu+=$2; if($2>mx)mx=$2; conns+=$5; if($5>mc)mc=$5; act+=$6; if($6>ma)ma=$6;
  if(n==1){r0=$8;h0=$9;t0=$10;f0=$11;c0=$12;ts=$1} r1=$8;h1=$9;t1=$10;f1=$11;c1=$12;te=$1; mem=$3; bio=$4 }
 END { d=te-ts; printf "n=%d span=%.0fs cpu_avg=%.1f%% cpu_max=%.1f%% conns_avg=%.1f conns_max=%d active_avg=%.1f active_max=%d blks_read/s=%.0f blks_hit/s=%.0f tup_returned/s=%.0f tup_fetched/s=%.0f commits/s=%.1f mem=%s blockio_end=%s\n", n, d, cpu/n, mx, conns/n, mc, act/n, ma, (r1-r0)/d, (h1-h0)/d, (t1-t0)/d, (f1-f0)/d, (c1-c0)/d, mem, bio }' $1
