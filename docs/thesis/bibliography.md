# Список литературы (только проверенные источники)

Каждый источник проверен по arXiv / DOI / странице издательства. Непроверенное сюда не вносить.

## 1. Консенсус PoS, реорганизации и правила подтверждения

1. Schwarz-Schilling C., Neu J., Monnot B., Asgaonkar A., Tas E. N., Tse D.
   *Three Attacks on Proof-of-Stake Ethereum* // Financial Cryptography and Data Security (FC 2022).
   LNCS, vol. 13411. Springer, 2022. P. 560–576. DOI: `10.1007/978-3-031-18283-9_28`. arXiv: `2110.10086`.
   *Тезис:* формализация ex-ante и ex-post реорганизаций в LMD-GHOST / Gasper.

2. Pavloff U., Amoussou-Guenou Y., Tucci-Piergiovanni S.
   *Ethereum Proof-of-Stake under Scrutiny* (позже переработана как *Ethereum Proof-of-Stake and the Probabilistic Bouncing Attack*) //
   arXiv: `2210.16070`. 2022.
   *Тезис:* анализ безопасности и вероятностной живости консенсуса Gasper.

3. Cortes-Goicoechea M., Mohandas-Daryanani T., Muñoz-Tapia J. L., Bautista-Gomez L.
   *Autopsy of Ethereum's Post-Merge Reward System* // IEEE ICBC 2023. arXiv: `2303.09850`.
   *Тезис:* эмпирический анализ участия валидаторов, наград и коротких реорганизаций после The Merge.

4. Grandjean D., Heimbach L., Wattenhofer R.
   *Ethereum Proof-of-Stake Consensus Layer: Participation and Decentralization* // arXiv: `2306.10777`. 2023.
   *Тезис:* продольное исследование Beacon Chain (участие, централизация, влияние сбоев клиентов).

5. Saltini R., Kalinin M., Zanolini L., D'Amato F., Asgaonkar A., Zhang C.
   *A Fast Confirmation Rule for the Ethereum Consensus Protocol* // arXiv: `2405.00549`. 2024.
   *Тезис:* правило быстрого подтверждения для Ethereum PoS на основе весов аттестаций LMD-GHOST и Casper FFG.

## 2. Компромисс риск–задержка и глубина подтверждения

6. Guo D., Ren L.
   *Bitcoin's Latency–Security Analysis Made Simple* // ACM AFT 2022. arXiv: `2203.06357`.
   *Тезис:* строгие верхние и нижние границы вероятности нарушения безопасности в модели Накамото (PoW) в зависимости от глубины подтверждения и задержки распространения.

7. Doğer M., Ulukus S.
   *Transaction Capacity, Security and Latency in Blockchains* // arXiv: `2402.10138`. 2024.
   *Тезис:* теоретический компромисс пропускной способности, безопасности и задержки с использованием моделей массового обслуживания.

8. Hicks E., Oglio J., Nesterenko M., Sharma G.
   *When Can You Trust Bitcoin? Value-Dependent Block Confirmation to Determine Transaction Finality* //
   7th Conference on Blockchain Research & Applications for Innovative Networks and Services (BRAINS 2025).
   arXiv: `2511.15421`. 2025.
   *Тезис:* зависимость оптимальной глубины подтверждения от ценности транзакции и допустимого риска (для PoW / Bitcoin).

## 3. Точечные процессы, доверительные границы и конформный контроль риска

9. Clopper C. J., Pearson E. S.
   *The use of confidence or fiducial limits illustrated in the case of the binomial* //
   Biometrika. 1934. Vol. 26, No. 4. P. 404–413. DOI: `10.1093/biomet/26.4.404`.
   *Тезис:* точные доверительные границы для биномиальной доли (включая редкие и нулевые события).

10. Ogata Y.
    *Statistical Models for Earthquake Occurrences and Residual Analysis for Point Processes* //
    Journal of the American Statistical Association (JASA). 1988. Vol. 83, No. 401. P. 9–27.
    DOI: `10.1080/01621459.1988.10478560`.
    *Тезис:* самовозбуждающийся процесс Хоукса и диагностика качества подгонки по компенсированным остаткам.

11. Luo R., Krishnamurthy V., Blasch E.
    *Hawkes Process Modeling of Block Arrivals in Bitcoin Blockchain* // arXiv: `2203.16666`. 2022.
    *Тезис:* применение процессов Хоукса для моделирования само- и кросс-возбуждения интервалов прибытия блоков в Bitcoin.

12. Angelopoulos A. N., Bates S., Fisch A., Lei L., Schuster T.
    *Conformal Risk Control* // ICLR 2024 (spotlight). arXiv: `2208.02814`.
    *Тезис:* бездистрибуционный контроль ожидаемого риска для монотонных функций потерь.

## 4. Латентные модели шумных наблюдателей и идентифицируемость

13. Dawid A. P., Skene A. M.
    *Maximum Likelihood Estimation of Observer Error-Rates Using the EM Algorithm* //
    Journal of the Royal Statistical Society. Series C (Applied Statistics). 1979. Vol. 28, No. 1. P. 20–28.
    DOI: `10.2307/2346806`.
    *Тезис:* классическая модель оценки латентной истины и матриц ошибок наблюдателей через EM-алгоритм.

14. Anandkumar A., Ge R., Hsu D., Kakade S. M., Telgarsky M.
    *Tensor Decompositions for Learning Latent Variable Models* //
    Journal of Machine Learning Research (JMLR). 2014. Vol. 15. P. 2773–2832. arXiv: `1210.7559`.
    *Тезис:* идентифицируемость и восстановление параметров латентных моделей через тензорные разложения 3-го порядка (на базе теоремы Крускала).

15. Zhang Y., Chen X., Zhou D., Jordan M. I.
    *Spectral Methods Meet EM: A Provably Optimal Algorithm for Crowdsourcing* //
    JMLR. 2016. Vol. 17, Paper 102. P. 1–44. arXiv: `1406.3824`.
    *Тезис:* спектральная инициализация и гарантии сходимости EM для модели Dawid–Skene при $n \ge 3$ наблюдателях.

## 5. Инженерный контекст (индексация и валидация данных RPC)

16. Zheng P., Zheng Z., Wu J., Dai H.-N.
    *XBlock-ETH: Extracting and Exploring Blockchain Data From Ethereum* //
    IEEE Open Journal of the Computer Society. 2020. Vol. 1. P. 95–106. DOI: `10.1109/OJCS.2020.2990458`.

17. Li Y., Zheng K., Yan Y., Liu Q., Zhou X.
    *EtherQL: A Query Layer for Blockchain System* //
    DASFAA 2017. LNCS, vol. 10178. Springer, 2017. DOI: `10.1007/978-3-319-55699-4_34`.

18. Chatzigiannis P., Baldimtsi F., Chalkias K.
    *SoK: Blockchain Light Clients* //
    Financial Cryptography and Data Security (FC 2022). LNCS, vol. 13411. Springer, 2022. P. 615–641.
    DOI: `10.1007/978-3-031-18283-9_31`.

---

> **Заметка о проверке:** При проверке внешних рецензий были отброшены и не включены ссылки `arXiv:2601.21593` и `arXiv:2603.06029`, так как по фактическому индексу arXiv они не относятся к инфраструктуре Ethereum RPC.
