# Part 3: monthly income ideas, index only (exploratory)

## Conclusion

**None of the five ideas passes, and none of the 94 parameter variants made money in both 2021–2024 and 2025–2026 at one lot.** Do not fund any of them. A plan promising ₹50k–₹1L a month on ₹12.5L is not supported here: at about 75% margin use the median month ranged from −₹11k to +₹37k, with worst months of −₹2.4L to −₹3.6L.

## Method

- NSE Bhavcopy daily data, NIFTY and BANKNIFTY, 2021-01-01 to 2026-12-23, weekly expiries included. BANKNIFTY has only monthly expiries after November 2024.
- A standalone research simulator (untracked, `cmd/_bench_tmp/ideas`), not the trading engine. No production code or settings changed.
- One position per index per idea. Every structure is defined-risk. No Phoenix and no averaging.
- Entries and exits at daily closes, ₹0.50 or ₹0.25 slippage per unit per leg, exact charges. Exit at 1 trading day to expiry, or earlier at 50% of credit (condor, spreads) or 50% of debit (long fly). No stop-loss.
- Signals use only prior-day data: VIX close, underlying SMA and prior-day return.
- Margin is an **estimate, not SPAN + Exposure**: (spread width − credit, or debit paid) × quantity + 2% of notional.
- Parameters were chosen on 2021–2024 only (P&L ÷ max drawdown at one lot and ₹0.50; least negative if none was positive), then run unchanged on 2025–2026.
- **Pass** needs all of: profit in 2021–24; 2025–26 at least ₹1,62,500 (6.5%/yr); 6-year total at least ₹4,87,500; and drawdown small enough that peak margin still fits in ₹12.5L. All at ₹0.50.

Two limits on the out-of-sample test:
- I had already seen how 2025–26 behaved while running Parts 1 and 2, so it is not a pristine holdout.
- The first run priced thinly traded in-the-money options off stale closes. I changed the pricing to put-call parity from the liquid side and re-ran. The grids, selection rule and selected variants did not change.

## The five ideas

| # | Idea | Parameters tested |
|---|---|---|
| 1 | Iron condor, wings 1% beyond the shorts | short distance 1.5 / 2 / 2.5%; entry 4 or 9 days to expiry |
| 2 | VIX barbell: condor (frozen from 1) when VIX is high enough and not spiking, else cash or long fly | VIX ≥ 12 / 14 / 16; 5-day rise ≤ 10 / 20%; calm mode |
| 3 | Trend credit spread: put spread in an uptrend, call spread in a downtrend | SMA 20 or 50; chop band 0 or 1%; short 1 or 2% out |
| 4 | Double calendar (sell near expiry, buy the next) | near expiry 4 or 9 days; strikes at 0 or ±1.5% |
| 5 | Put spread the day after a sharp fall | fall ≥ 1 or 1.5%; short 1 or 2% out |

Ideas 4 and 5 are my own additions.

## Results at 1 lot per index

| Idea | Green months /72 | Green /24 (2025–26) | Median month | Best month | Worst month | Max DD ₹ (%) | Peak margin | Verdict |
|---|--:|--:|--:|--:|--:|--:|--:|---|
| 1. Iron condor | 30 (42%) | 13 (54%) | −1,425 | 19,475 | −23,313 | 93,422 (7%) | 1,09,194 | **Fail** |
| 2. VIX barbell | 34 (47%) | 12 (50%) | −566 | 32,516 | −45,641 | 88,887 (7%) | 1,32,145 | **Fail** |
| 3. Trend credit spread | 45 (62%) | 16 (67%) | 1,659 | 24,116 | −23,472 | 96,483 (8%) | 1,14,391 | **Fail** |
| 4. Double calendar | 31 (43%) | 12 (50%) | −1,091 | 32,054 | −30,474 | 1,43,644 (11%) | 1,15,915 | **Fail** |
| 5. Put spread after a down day | 46 (64%) | 12 (50%) | 795 | 9,592 | −23,501 | 40,745 (3%) | 88,853 | **Fail** |

| Idea | 2021–24 ₹0.50 | 2025–26 ₹0.50 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr |
|---|--:|--:|--:|--:|--:|--:|
| 1. Iron condor | −47,831 | 18,219 | **−29,612** | −0.4 | −5,812 | −0.1 |
| 2. VIX barbell | −1,122 | −19,022 | **−20,144** | −0.3 | 2,498 | 0.0 |
| 3. Trend credit spread | −20,404 | 15,937 | **−4,467** | −0.1 | 10,547 | 0.1 |
| 4. Double calendar | −11,205 | 9,943 | **−1,262** | −0.0 | 21,146 | 0.3 |
| 5. Put spread after a down day | 36,870 | −20,996 | **15,873** | 0.2 | 22,748 | 0.3 |

At one lot, fixed brokerage is a large drag: the condor's 284 trades alone carry about ₹54k of brokerage and GST.

## Results scaled to about 75% of margin

The brief asked for scaling only if a candidate passed. None did; this is shown so the risk of scaling is visible. Lots are set at entry to fit about ₹4.69L per index.

| Idea | Green months /72 | Green /24 (2025–26) | Median month | Best month | Worst month | Max DD ₹ (%) | Peak margin | Verdict |
|---|--:|--:|--:|--:|--:|--:|--:|---|
| 1. Iron condor | 33 (46%) | 14 (58%) | −2,971 | 2,73,323 | −2,93,505 | 10,80,712 (86%) | 9,35,701 | **Fail** |
| 2. VIX barbell | 37 (51%) | 12 (50%) | 2,876 | 2,97,293 | −3,03,676 | 11,69,492 (94%) | 9,33,646 | **Fail** |
| 3. Trend credit spread | 45 (62%) | 16 (67%) | 36,869 | 2,58,053 | −2,98,461 | 11,16,756 (89%) | 9,34,638 | **Fail** |
| 4. Double calendar | 33 (46%) | 13 (54%) | −10,843 | 3,81,297 | −3,59,825 | 16,17,258 (129%) | 9,34,687 | **Fail** |
| 5. Put spread after a down day | 47 (65%) | 12 (50%) | 13,844 | 1,83,427 | −2,35,615 | 4,74,205 (38%) | 9,35,107 | **Fail** |

| Idea | 2021–24 ₹0.50 | 2025–26 ₹0.50 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr |
|---|--:|--:|--:|--:|--:|--:|
| 1. Iron condor | −2,91,294 | 2,83,597 | **−7,697** | −0.1 | 3,77,933 | 5.0 |
| 2. VIX barbell | 6,57,268 | 1,10,321 | **7,67,590** | 10.2 | 11,06,091 | 14.7 |
| 3. Trend credit spread | 70,546 | 2,54,711 | **3,25,256** | 4.3 | 5,55,617 | 7.4 |
| 4. Double calendar | 70,287 | 1,52,134 | **2,22,421** | 3.0 | 5,74,157 | 7.7 |
| 5. Put spread after a down day | 9,67,262 | −1,73,782 | **7,93,480** | 10.6 | 9,03,574 | 12.0 |

- The barbell (10.2%/yr) and the post-fall spread (10.6%/yr) clear the hurdle on the 6-year total but **fail**: the barbell makes only ₹1.10L in 2025–26 with a drawdown of 94% of capital, and the post-fall spread makes ₹9.67L in 2021–24 and then loses ₹1.74L.
- Drawdowns of 86–129% of capital mean the account could not have kept this size.
- Results are very sensitive to fills. Going from ₹0.25 to ₹0.50 slippage costs the condor about ₹3.86L over six years. Real fills on four legs at daily closes are unlikely to be this good.

## Signs of curve-fitting

| Idea | Frozen parameters | Variants | Profitable 2021–24 | Profitable 2025–26 | Both | Trades | Win rate |
|---|---|--:|--:|--:|--:|--:|--:|
| 1. Iron condor | short ±1.5%, entry 9 DTE | 6 | 0 | 1 | 0 | 284 | 62% |
| 2. VIX barbell | condor ±1.5%/9D when VIX>=14 and 5d rise<=20%, else long fly | 72 | 0 | 28 | 0 | 274 | 58% |
| 3. Trend credit spread | SMA20, chop band 1%, short 2% OTM | 8 | 0 | 8 | 0 | 368 | 80% |
| 4. Double calendar | near 9 DTE, strikes ±0.0% | 4 | 0 | 1 | 0 | 270 | 49% |
| 5. Put spread after a down day | after a 1.0% down day, short 2% OTM | 4 | 4 | 0 | 0 | 175 | 82% |

- All 8 trend variants lost in 2021–24 and all 8 made money in 2025–26.
- All 4 post-fall variants did the reverse.
- Win rates of 80% or more (ideas 3 and 5) did not translate into a dependable profit.

## What this does and does not show

It shows that these simple daily-close versions have no reliable edge after costs. It does not rule out intraday management, stops, or better strike selection by delta, none of which daily data can test properly. The sensible next step is to stay in paper/dry-run and collect real multi-leg fill prices before testing anything more complex.
